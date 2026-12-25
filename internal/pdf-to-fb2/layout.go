package pdftofb2

import (
	"crypto/sha256"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	edgeLines    = 2    // lines checked for running headers at each page edge
	minRepeats   = 3    // pages a header, footer or logo must appear on
	headingScale = 1.15 // heading font size relative to the body text
	maxHeading   = 200  // characters; longer large text is not a heading
)

type blockKind int

const (
	paragraph blockKind = iota
	heading
	illustration
)

type block struct {
	kind blockKind
	runs []run   // paragraph, heading
	pic  picture // illustration
}

// chapterStart matches headings set in the body font size.
var chapterStart = regexp.MustCompile(`(?i)^(глава|часть|пролог|эпилог|предисловие|послесловие|введение|заключение|chapter|part|prologue|epilogue|preface|introduction|conclusion)([\s.:]+([\divxlc]+|[\p{L}]+))?[.:]?$`)

var number = regexp.MustCompile(`\d+`)

// layout rebuilds headings, paragraphs and illustrations from page lines.
func layout(doc *document) []block {
	sizes := map[float64]int{}
	for _, p := range doc.pages {
		for _, l := range p.lines {
			sizes[l.size] += utf8.RuneCountInString(l.text())
		}
	}
	body := mostCommon(sizes)
	pages := dropRepeats(doc.pages, body*headingScale)

	pitches := map[float64]int{}
	words := map[string]bool{} // hyphenated words seen inside a line
	for _, p := range pages {
		for i, l := range p.lines {
			text := l.text()
			if i > 0 && p.lines[i-1].base > l.base {
				pitches[roundHalf(p.lines[i-1].base-l.base)]++
			}
			for _, w := range strings.Fields(text) {
				if strings.Contains(w, "-") {
					words[normalWord(w)] = true
				}
			}
		}
	}
	b := &builder{body: body, pitch: mostCommon(pitches), words: words}

	for _, p := range pages {
		b.addPage(p)
	}
	b.flush()
	return b.blocks
}

// dropRepeats removes running headers, footers, page numbers and logos, as well
// as page scans that lie behind a recognised text layer. Text of largeSize and up
// is kept, since chapter titles may be numbered in step with the pages.
func dropRepeats(pages []page, largeSize float64) []page {
	lineSeen := map[string]int{}
	picSeen := map[[sha256.Size]byte]int{}
	for i, p := range pages {
		keys := map[string]bool{}
		for j := range p.lines {
			if p.lines[j].size < largeSize && isEdge(p, j) {
				keys[repeatKey(p.lines[j], i)] = true
			}
		}
		for k := range keys {
			lineSeen[k]++
		}
		pics := map[[sha256.Size]byte]bool{}
		for _, pic := range p.images {
			pics[pic.hash] = true
		}
		for h := range pics {
			picSeen[h]++
		}
	}

	out := make([]page, len(pages))
	for i, p := range pages {
		letters := 0
		for j, l := range p.lines {
			if k := repeatKey(l, i); k != "" && l.size < largeSize && isEdge(p, j) && lineSeen[k] >= minRepeats {
				continue
			}
			out[i].lines = append(out[i].lines, l)
			letters += utf8.RuneCountInString(l.text())
		}
		for _, pic := range p.images {
			if picSeen[pic.hash] >= minRepeats || pic.fullPage && letters > 100 {
				continue
			}
			out[i].images = append(out[i].images, pic)
		}
	}
	return out
}

// isEdge reports whether the line is among the topmost or lowest on its page.
func isEdge(p page, i int) bool {
	above, below := 0, 0
	for _, l := range p.lines {
		if l.base > p.lines[i].base+1 {
			above++
		}
		if l.base < p.lines[i].base-1 {
			below++
		}
	}
	return above < edgeLines || below < edgeLines
}

// repeatKey is equal for the same header on different pages. Numbers are taken
// relative to the page index, so "Page 7" and "Page 8" on consecutive pages
// match, while "Chapter 1" and "Chapter 2" further apart do not. Lines with no
// letters or digits, such as "* * *", have no key.
func repeatKey(l line, pageIndex int) string {
	text := l.text()
	if !strings.ContainsFunc(text, isAlnum) {
		return ""
	}
	return number.ReplaceAllStringFunc(text, func(s string) string {
		n, err := strconv.Atoi(s)
		if err != nil {
			return s
		}
		return "#" + strconv.Itoa(n-pageIndex)
	})
}

type builder struct {
	body, pitch float64
	words       map[string]bool

	blocks  []block
	cur     block     // open paragraph or heading, empty if no runs
	last    line      // last line added to cur
	lastCol column    // column of last
	pending []picture // illustrations met inside the open paragraph
	dropCap []run     // large initial to prepend to the next line
}

// column is the horizontal extent of a run of lines going down the page.
type column struct{ left, right float64 }

func (b *builder) addPage(p page) {
	images := p.images
	for start := 0; start < len(p.lines); {
		end := start + 1
		for end < len(p.lines) && p.lines[end].base <= p.lines[end-1].base+b.body {
			end++
		}
		col := b.columnOf(p.lines[start:end])
		rights := justifiedRights(p.lines[start:end])
		for i, l := range p.lines[start:end] {
			lineCol := col
			if rights[i] > 0 {
				lineCol.right = rights[i]
			}
			for len(images) > 0 && images[0].middle > l.base {
				b.addImage(images[0])
				images = images[1:]
			}
			b.addLine(l, lineCol, i == 0)
		}
		start = end
	}
	for _, pic := range images {
		b.addImage(pic)
	}
}

func (b *builder) columnOf(lines []line) column {
	lefts := map[float64]int{}
	col := column{math.Inf(1), math.Inf(-1)}
	for _, l := range lines {
		if l.size < b.body*headingScale {
			lefts[math.Round(l.left)]++
		}
		col.left, col.right = min(col.left, l.left), max(col.right, l.right)
	}
	if len(lefts) > 0 {
		if common := mostCommon(lefts); lefts[common] > 1 {
			col.left = common
		}
	}
	// A few short lines say little about the width, so assume the previous one.
	if width := b.lastCol.right - b.lastCol.left; len(lines) < 4 && width > 0 {
		col.right = max(col.right, col.left+width)
	}
	return col
}

// justifiedRights returns the right edge of the justified block each line is in,
// 0 for other lines. Quotes and abstracts are often narrower than the column.
func justifiedRights(lines []line) []float64 {
	rights := make([]float64, len(lines))
	for start := 0; start < len(lines); {
		end := start + 1
		counts := map[float64]int{math.Round(lines[start].right): 1}
		for end < len(lines) && math.Abs(lines[end].left-lines[start].left) < 2 {
			counts[math.Round(lines[end].right)]++
			end++
		}
		if edge := mostCommon(counts); counts[edge] >= 3 && counts[edge]*2 >= end-start {
			for i := start; i < end; i++ {
				rights[i] = edge
			}
		}
		start = end
	}
	return rights
}

func (b *builder) addImage(pic picture) {
	if len(b.cur.runs) > 0 && b.cur.kind == paragraph {
		b.pending = append(b.pending, pic)
		return
	}
	b.flush()
	b.blocks = append(b.blocks, block{kind: illustration, pic: pic})
}

func (b *builder) addLine(l line, col column, newColumn bool) {
	text := l.text()
	large := l.size >= b.body*headingScale

	if large && utf8.RuneCountInString(text) == 1 && endsWithLetter(text) {
		b.flush()
		b.dropCap = l.runs
		return
	}
	kind := paragraph
	if strings.ContainsFunc(text, isAlnum) && (large && utf8.RuneCountInString(text) <= maxHeading || chapterStart.MatchString(text)) {
		kind = heading
	}

	if len(b.dropCap) > 0 {
		l.runs = append([]run{{text: runsText(b.dropCap), bold: l.runs[0].bold, italic: l.runs[0].italic}}, l.runs...)
		b.dropCap = nil
	}
	if len(b.cur.runs) > 0 && (kind != b.cur.kind || b.startsBlock(l, col, newColumn)) {
		b.flush()
	}
	b.cur.kind = kind
	b.join(l)
	b.last, b.lastCol = l, col
}

// startsBlock reports whether l begins a new block of the same kind as the open one.
func (b *builder) startsBlock(l line, col column, newColumn bool) bool {
	gap := b.last.base - l.base
	if b.cur.kind == heading {
		return newColumn || math.Abs(l.size-b.last.size) > 1 || gap > 2*l.size
	}
	if b.last.hyphenated {
		return false
	}
	if !newColumn && b.pitch > 0 && gap > 1.4*b.pitch {
		return true
	}
	text := l.text()
	if startsWithBullet(text) {
		return true
	}
	indent, lastIndent := l.left-col.left, b.last.left-b.lastCol.left
	hanging := startsWithBullet(b.cur.runs[0].text)
	if !hanging && indent > 0.7*l.size && indent-lastIndent > 0.5*l.size {
		return true
	}
	// Two indented lines in a row are usually a block indented as a whole, but
	// with a leading dash they are one-line paragraphs of dialogue.
	if indent > 0.7*l.size && strings.ContainsAny(string([]rune(text)[0]), "—–-") {
		return true
	}
	// If the first word had room on the previous line, the break was deliberate.
	word, _, _ := strings.Cut(text, " ")
	charWidth := (l.right - l.left) / float64(utf8.RuneCountInString(text))
	need := charWidth * float64(utf8.RuneCountInString(word)+2)
	return b.lastCol.right-b.last.right > need+0.5*l.size
}

// join appends a line to the open block, undoing hyphenation.
func (b *builder) join(l line) {
	if len(b.cur.runs) > 0 {
		tail := &b.cur.runs[len(b.cur.runs)-1]
		switch {
		case !b.last.hyphenated:
			tail.text += " "
		case b.keepsHyphen(runsText(b.cur.runs), l.text()):
			tail.text += "-"
		}
	}
	for _, r := range l.runs {
		if n := len(b.cur.runs); n > 0 && b.cur.runs[n-1].bold == r.bold && b.cur.runs[n-1].italic == r.italic {
			b.cur.runs[n-1].text += r.text
		} else {
			b.cur.runs = append(b.cur.runs, r)
		}
	}
}

// keepsHyphen tells a compound word broken at its own hyphen from a word that
// was hyphenated to fit the line.
func (b *builder) keepsHyphen(before, after string) bool {
	first, _ := utf8.DecodeRuneInString(after)
	if !unicode.IsLower(first) || !endsWithLetter(before) {
		return true
	}
	head := before[strings.LastIndex(before, " ")+1:]
	tail, _, _ := strings.Cut(after, " ")
	return b.words[normalWord(head+"-"+tail)]
}

func (b *builder) flush() {
	if len(b.dropCap) > 0 { // nothing followed the initial
		b.cur.runs, b.dropCap = append(b.cur.runs, b.dropCap...), nil
	}
	if len(b.cur.runs) > 0 {
		if b.last.hyphenated { // the block ended on a real hyphen
			b.cur.runs[len(b.cur.runs)-1].text += "-"
		}
		b.blocks = append(b.blocks, b.cur)
	}
	for _, pic := range b.pending {
		b.blocks = append(b.blocks, block{kind: illustration, pic: pic})
	}
	b.cur, b.last, b.pending = block{}, line{}, nil
}

func startsWithBullet(s string) bool {
	r, _ := utf8.DecodeRuneInString(s)
	return strings.ContainsRune("•▪●◦■", r)
}

func normalWord(w string) string {
	return strings.ToLower(strings.TrimFunc(w, func(r rune) bool { return !isAlnum(r) }))
}

func isAlnum(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

func endsWithLetter(s string) bool {
	r, _ := utf8.DecodeLastRuneInString(s)
	return unicode.IsLetter(r)
}

func roundHalf(f float64) float64 { return math.Round(f*2) / 2 }

// mostCommon returns the key with the highest count, the smallest one on a tie.
func mostCommon(counts map[float64]int) float64 {
	best, bestCount := 0.0, 0
	for k, n := range counts {
		if n > bestCount || n == bestCount && k < best {
			best, bestCount = k, n
		}
	}
	return best
}

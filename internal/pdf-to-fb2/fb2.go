package pdftofb2

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
)

const programName = "lovely-pdf-bot"

// render writes the document as FB2: a flat list of sections, one per heading.
func render(doc *document, fallbackTitle string) ([]byte, error) {
	blocks := layout(doc)

	title := doc.title
	if title == "" {
		title = fallbackTitle
	}
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return nil, err
	}
	now := time.Now()

	w := &writer{ids: map[[sha256.Size]byte]string{}}
	w.raw(xml.Header)
	w.raw(`<FictionBook xmlns="http://www.gribuser.ru/xml/fictionbook/2.0" xmlns:l="http://www.w3.org/1999/xlink">` + "\n")
	w.raw("<description>\n<title-info>\n<genre>unrecognised</genre>\n")
	for _, a := range parseAuthors(doc.author) {
		w.raw("<author>")
		for _, f := range a {
			w.element(f.tag, f.value)
		}
		w.raw("</author>\n")
	}
	w.element("book-title", title)
	// An image that fills the first page is the cover.
	if len(blocks) > 0 && blocks[0].kind == illustration && blocks[0].pic.fullPage && len(doc.pages[0].images) > 0 &&
		blocks[0].pic.hash == doc.pages[0].images[0].hash {
		w.raw("\n<coverpage>")
		w.image(blocks[0].pic)
		w.raw("</coverpage>")
		blocks = blocks[1:]
	}
	w.raw("\n<lang>" + detectLang(blocks) + "</lang>\n</title-info>\n")
	w.raw("<document-info>\n<author><nickname>" + programName + "</nickname></author>\n")
	w.raw("<program-used>" + programName + "</program-used>\n")
	w.raw(fmt.Sprintf("<date value=%q>%s</date>\n", now.Format("2006-01-02"), now.Format("2006-01-02")))
	w.raw(fmt.Sprintf("<id>%x</id>\n<version>1.0</version>\n</document-info>\n</description>\n", id))

	w.raw("<body>\n")
	w.sections(blocks)
	w.raw("</body>\n")

	for _, pic := range w.pics {
		w.raw(`<binary id="` + w.ids[pic.hash] + `" content-type="image/jpeg">`)
		w.raw(base64.StdEncoding.EncodeToString(pic.jpeg))
		w.raw("</binary>\n")
	}
	w.raw("</FictionBook>\n")
	return w.buf.Bytes(), nil
}

type writer struct {
	buf  bytes.Buffer
	ids  map[[sha256.Size]byte]string
	pics []picture
}

func (w *writer) raw(s string) { w.buf.WriteString(s) }

func (w *writer) text(s string) { _ = xml.EscapeText(&w.buf, []byte(s)) }

func (w *writer) element(tag, s string) {
	w.raw("<" + tag + ">")
	w.text(s)
	w.raw("</" + tag + ">")
}

func (w *writer) image(pic picture) {
	id, ok := w.ids[pic.hash]
	if !ok {
		id = fmt.Sprintf("img%d.jpg", len(w.pics)+1)
		w.ids[pic.hash] = id
		w.pics = append(w.pics, pic)
	}
	w.raw(`<image l:href="#` + id + `"/>`)
}

func (w *writer) sections(blocks []block) {
	for i := 0; i < len(blocks) || i == 0; {
		w.raw("<section>\n")
		if i < len(blocks) && blocks[i].kind == heading {
			w.raw("<title>")
			for ; i < len(blocks) && blocks[i].kind == heading; i++ {
				w.raw("<p>")
				w.text(runsText(blocks[i].runs))
				w.raw("</p>")
			}
			w.raw("</title>\n")
		}
		// The schema reads a leading image as the section's own, which must be
		// followed by text, so sections open with an empty line in that case.
		if i == len(blocks) || blocks[i].kind != paragraph {
			w.raw("<empty-line/>\n")
		}
		for ; i < len(blocks) && blocks[i].kind != heading; i++ {
			if blocks[i].kind == illustration {
				w.image(blocks[i].pic)
			} else {
				w.raw("<p>")
				w.runs(blocks[i].runs)
				w.raw("</p>")
			}
			w.raw("\n")
		}
		w.raw("</section>\n")
	}
}

func (w *writer) runs(runs []run) {
	for _, r := range runs {
		if r.bold {
			w.raw("<strong>")
		}
		if r.italic {
			w.raw("<emphasis>")
		}
		w.text(r.text)
		if r.italic {
			w.raw("</emphasis>")
		}
		if r.bold {
			w.raw("</strong>")
		}
	}
}

var fileTitle = regexp.MustCompile(`(?i)\.(docx?|rtf|odt|txt|pdf|indd|qxd|tex|dvi|html?)$`)

// cleanTitle drops titles that authoring software fills in by itself.
func cleanTitle(s string) string {
	s = strings.TrimSpace(s)
	switch {
	case strings.HasPrefix(s, "Microsoft Word - "), fileTitle.MatchString(s), strings.EqualFold(s, "untitled"):
		return ""
	}
	return s
}

type nameField struct{ tag, value string }

// parseAuthors splits the PDF author string into FB2 name fields. FB2 requires
// at least one author, so an unknown one gets an empty nickname.
func parseAuthors(s string) [][]nameField {
	parts := strings.Split(s, ";")
	if len(parts) == 1 {
		parts = strings.Split(s, ",")
		if len(parts) == 2 && len(strings.Fields(parts[0])) == 1 { // "Tolstoy, Leo"
			parts = []string{parts[1] + " " + parts[0]}
		}
	}
	var authors [][]nameField
	for _, p := range parts {
		switch f := strings.Fields(p); len(f) {
		case 0:
		case 1:
			authors = append(authors, []nameField{{"nickname", f[0]}})
		case 2:
			authors = append(authors, []nameField{{"first-name", f[0]}, {"last-name", f[1]}})
		default:
			last := len(f) - 1
			authors = append(authors, []nameField{
				{"first-name", f[0]}, {"middle-name", strings.Join(f[1:last], " ")}, {"last-name", f[last]},
			})
		}
	}
	if len(authors) == 0 {
		authors = [][]nameField{{{"nickname", ""}}}
	}
	return authors
}

func detectLang(blocks []block) string {
	cyrillic, latin := 0, 0
	for _, b := range blocks {
		for _, r := range runsText(b.runs) {
			switch {
			case unicode.Is(unicode.Cyrillic, r):
				cyrillic++
			case unicode.Is(unicode.Latin, r):
				latin++
			}
		}
	}
	if cyrillic > latin {
		return "ru"
	}
	return "en"
}

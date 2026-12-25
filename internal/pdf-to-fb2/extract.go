package pdftofb2

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"log"
	"math"
	"sort"
	"strings"
	"unicode"

	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/enums"
	"github.com/klippa-app/go-pdfium/references"
	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/responses"
)

const (
	hyphenMark = "\x02" // PDFium's replacement for a hyphen that ends a line

	minImagePixels = 32         // smaller images are bullets and rules
	minImagePoints = 20.0       // same, by size on the page
	maxImagePixels = 40_000_000 // guards against decompression bombs
	fullPageShare  = 0.8        // of the page area

	pdfItalicFlag = 1 << 6 // PDF font descriptor flags
	pdfBoldFlag   = 1 << 18
)

type document struct {
	ref           references.FPDF_DOCUMENT
	title, author string
	pages         []page
}

type page struct {
	lines  []line
	images []picture
}

// run is a piece of text in one style.
type run struct {
	text         string
	bold, italic bool
}

// line is one line of text. Coordinates are in points, y grows upwards.
type line struct {
	runs        []run
	left, right float64
	base        float64 // approximate baseline
	size        float64 // font size of most characters
	hyphenated  bool    // ended with a hyphen, which is not in runs
}

func (l line) text() string { return runsText(l.runs) }

func runsText(runs []run) string {
	var sb strings.Builder
	for _, r := range runs {
		sb.WriteString(r.text)
	}
	return sb.String()
}

type picture struct {
	jpeg     []byte
	hash     [sha256.Size]byte
	middle   float64 // vertical centre on the page
	fullPage bool
}

func extract(inst pdfium.Pdfium, data []byte) (*document, error) {
	opened, err := inst.OpenDocument(&requests.OpenDocument{File: &data})
	if err != nil {
		return nil, fmt.Errorf("open: %w", err)
	}
	doc := &document{ref: opened.Document}

	if meta, err := inst.GetMetaData(&requests.GetMetaData{Document: doc.ref, Tags: &[]string{"Title", "Author"}}); err == nil {
		for _, t := range meta.Tags {
			switch t.Tag {
			case "Title":
				doc.title = cleanTitle(t.Value)
			case "Author":
				doc.author = strings.TrimSpace(t.Value)
			}
		}
	}

	count, err := inst.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: doc.ref})
	if err != nil {
		return nil, fmt.Errorf("count pages: %w", err)
	}
	for i := 0; i < count.PageCount; i++ {
		req := pageRequest(doc, i)
		text, err := inst.GetPageTextStructured(&requests.GetPageTextStructured{
			Page:                   req,
			Mode:                   requests.GetPageTextStructuredModeChars,
			CollectFontInformation: true,
		})
		if err != nil {
			return nil, fmt.Errorf("page %d: %w", i+1, err)
		}
		// A broken image should not cost the user the whole book.
		images, err := extractImages(inst, req)
		if err != nil {
			log.Printf("warn: pdf to fb2: images on page %d: %v", i+1, err)
		}
		doc.pages = append(doc.pages, page{lines: splitLines(dropRotated(text.Chars)), images: images})
	}
	return doc, nil
}

// dropRotated removes watermarks and margin stamps: text at an angle on a page
// that is mostly upright.
func dropRotated(chars []*responses.GetPageTextStructuredChar) []*responses.GetPageTextStructuredChar {
	var upright []*responses.GetPageTextStructuredChar
	for _, c := range chars {
		if math.Abs(math.Sin(c.Angle)) < 0.1 {
			upright = append(upright, c)
		}
	}
	if len(upright)*2 < len(chars) {
		return chars
	}
	return upright
}

// splitLines groups the characters of a page, which come in reading order.
func splitLines(chars []*responses.GetPageTextStructuredChar) []line {
	var lines []line
	var cur []*responses.GetPageTextStructuredChar
	flush := func(hyphenated bool) {
		if l, ok := newLine(cur, hyphenated); ok {
			lines = append(lines, l)
		}
		cur = nil
	}
	for _, c := range chars {
		switch c.Text {
		case "\r", "\n":
			flush(false)
		case hyphenMark, "\ufffe":
			flush(true)
		default:
			cur = append(cur, c)
		}
	}
	flush(false)
	return lines
}

var ligatures = strings.NewReplacer(
	"\ufb00", "ff", "\ufb01", "fi", "\ufb02", "fl", "\ufb03", "ffi", "\ufb04", "ffl",
	"\u00a0", " ", "\t", " ",
)

func newLine(chars []*responses.GetPageTextStructuredChar, hyphenated bool) (line, bool) {
	l := line{hyphenated: hyphenated}
	var bottoms []float64
	sizes := map[float64]int{}
	space := true // swallows leading and repeated spaces

	for _, c := range chars {
		text := ligatures.Replace(c.Text)
		if text == " " {
			if !space {
				l.runs[len(l.runs)-1].text += " "
				space = true
			}
			continue
		}
		if text == "" || strings.ContainsFunc(text, func(r rune) bool { return !unicode.IsPrint(r) && r != '\u00ad' }) {
			continue
		}
		space = false

		pos, font := c.PointPosition, c.FontInformation
		if len(bottoms) == 0 {
			l.left, l.right = pos.Left, pos.Right
		}
		l.left, l.right = min(l.left, pos.Left), max(l.right, pos.Right)
		bottoms = append(bottoms, pos.Bottom)
		sizes[roundHalf(font.RenderedSize)]++

		name := strings.ToLower(font.Name)
		bold := font.Weight >= 700 || font.Flags&pdfBoldFlag != 0 || strings.Contains(name, "bold")
		italic := font.Flags&pdfItalicFlag != 0 || strings.Contains(name, "italic") || strings.Contains(name, "oblique")
		if n := len(l.runs); n > 0 && l.runs[n-1].bold == bold && l.runs[n-1].italic == italic {
			l.runs[n-1].text += text
		} else {
			l.runs = append(l.runs, run{text, bold, italic})
		}
	}
	if len(bottoms) == 0 {
		return line{}, false
	}

	last := &l.runs[len(l.runs)-1]
	last.text = strings.TrimRight(last.text, " ")
	// Soft and typographic hyphens are not always recognised by PDFium.
	for _, h := range []string{"\u00ad", "\u2010", "-"} {
		if t, ok := strings.CutSuffix(last.text, h); ok && !hyphenated && endsWithLetter(t) {
			last.text, l.hyphenated = t, true
			break
		}
	}
	for i := range l.runs {
		l.runs[i].text = strings.ReplaceAll(l.runs[i].text, "\u00ad", "")
	}

	// Descenders are a minority, so the median bottom sits on the baseline.
	sort.Float64s(bottoms)
	l.base = bottoms[len(bottoms)/2]
	l.size = mostCommon(sizes)
	return l, true
}

func extractImages(inst pdfium.Pdfium, req requests.Page) ([]picture, error) {
	size, err := inst.GetPageSize(&requests.GetPageSize{Page: req})
	if err != nil {
		return nil, err
	}
	count, err := inst.FPDFPage_CountObjects(&requests.FPDFPage_CountObjects{Page: req})
	if err != nil {
		return nil, err
	}
	var pics []picture
	var firstErr error
	for i := 0; i < count.Count; i++ {
		obj, err := inst.FPDFPage_GetObject(&requests.FPDFPage_GetObject{Page: req, Index: i})
		if err != nil {
			return pics, err
		}
		kind, err := inst.FPDFPageObj_GetType(&requests.FPDFPageObj_GetType{PageObject: obj.PageObject})
		if err != nil {
			return pics, err
		}
		if kind.Type != enums.FPDF_PAGEOBJ_IMAGE {
			continue
		}
		b, err := inst.FPDFPageObj_GetBounds(&requests.FPDFPageObj_GetBounds{PageObject: obj.PageObject})
		if err != nil {
			return pics, err
		}
		w, h := float64(b.Right-b.Left), float64(b.Top-b.Bottom)
		if w < minImagePoints || h < minImagePoints {
			continue
		}
		data, err := imageJPEG(inst, obj.PageObject)
		if err != nil {
			firstErr = err
			continue
		}
		if data == nil {
			continue
		}
		pics = append(pics, picture{
			jpeg:     data,
			hash:     sha256.Sum256(data),
			middle:   float64(b.Top+b.Bottom) / 2,
			fullPage: w*h >= fullPageShare*size.Width*size.Height,
		})
	}
	sort.SliceStable(pics, func(i, j int) bool { return pics[i].middle > pics[j].middle })
	return pics, firstErr
}

// imageJPEG returns the image as JPEG, nil if its size is unsuitable.
func imageJPEG(inst pdfium.Pdfium, obj references.FPDF_PAGEOBJECT) ([]byte, error) {
	size, err := inst.FPDFImageObj_GetImagePixelSize(&requests.FPDFImageObj_GetImagePixelSize{ImageObject: obj})
	if err != nil {
		return nil, err
	}
	if size.Width < minImagePixels || size.Height < minImagePixels || size.Width*size.Height > maxImagePixels {
		return nil, nil
	}

	// Most photos are stored as JPEG already. CMYK ones are re-encoded, since
	// e-readers rarely support them.
	raw, err := inst.FPDFImageObj_GetImageDataRaw(&requests.FPDFImageObj_GetImageDataRaw{ImageObject: obj})
	if err == nil {
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(raw.Data))
		if err == nil && cfg.ColorModel != color.CMYKModel {
			return raw.Data, nil
		}
	}

	bmp, err := inst.FPDFImageObj_GetBitmap(&requests.FPDFImageObj_GetBitmap{ImageObject: obj})
	if err != nil {
		return nil, err
	}
	defer inst.FPDFBitmap_Destroy(&requests.FPDFBitmap_Destroy{Bitmap: bmp.Bitmap})
	img, err := bitmapImage(inst, bmp.Bitmap)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func bitmapImage(inst pdfium.Pdfium, bmp references.FPDF_BITMAP) (image.Image, error) {
	format, err := inst.FPDFBitmap_GetFormat(&requests.FPDFBitmap_GetFormat{Bitmap: bmp})
	if err != nil {
		return nil, err
	}
	width, err := inst.FPDFBitmap_GetWidth(&requests.FPDFBitmap_GetWidth{Bitmap: bmp})
	if err != nil {
		return nil, err
	}
	height, err := inst.FPDFBitmap_GetHeight(&requests.FPDFBitmap_GetHeight{Bitmap: bmp})
	if err != nil {
		return nil, err
	}
	stride, err := inst.FPDFBitmap_GetStride(&requests.FPDFBitmap_GetStride{Bitmap: bmp})
	if err != nil {
		return nil, err
	}
	buffer, err := inst.FPDFBitmap_GetBuffer(&requests.FPDFBitmap_GetBuffer{Bitmap: bmp})
	if err != nil {
		return nil, err
	}

	pix, bpp := buffer.Buffer, 0
	rect := image.Rect(0, 0, width.Width, height.Height)
	switch format.Format {
	case enums.FPDF_BITMAP_FORMAT_GRAY:
		bpp = 1
	case enums.FPDF_BITMAP_FORMAT_BGR:
		bpp = 3
	case enums.FPDF_BITMAP_FORMAT_BGRX, enums.FPDF_BITMAP_FORMAT_BGRA:
		bpp = 4
	default:
		return nil, fmt.Errorf("unsupported bitmap format %v", format.Format)
	}
	if stride.Stride < rect.Dx()*bpp || len(pix) < stride.Stride*rect.Dy() {
		return nil, fmt.Errorf("bitmap buffer too short")
	}
	if bpp == 1 {
		return &image.Gray{Pix: pix, Stride: stride.Stride, Rect: rect}, nil
	}
	out := image.NewRGBA(rect)
	for y := 0; y < rect.Dy(); y++ {
		for x := 0; x < rect.Dx(); x++ {
			src, dst := pix[y*stride.Stride+x*bpp:], out.Pix[y*out.Stride+x*4:]
			dst[0], dst[1], dst[2], dst[3] = src[2], src[1], src[0], 255
		}
	}
	return out, nil
}

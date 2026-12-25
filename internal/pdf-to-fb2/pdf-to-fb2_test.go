package pdftofb2

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"go/build"
	"image"
	"image/color"
	"image/png"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/jung-kurt/gofpdf"
)

const lorem = "Съешь ещё этих мягких французских булок да выпей чаю, и день наладится сам собой, как бывало уже не раз. "

// newPDF returns an A5 document with a Cyrillic font from the gofpdf module.
func newPDF(t *testing.T) *gofpdf.Fpdf {
	t.Helper()
	pkg, err := build.Import("github.com/jung-kurt/gofpdf", ".", build.FindOnly)
	if err != nil {
		t.Fatal(err)
	}
	pdf := gofpdf.New("P", "mm", "A5", filepath.Join(pkg.Dir, "font"))
	pdf.AddUTF8Font("d", "", "DejaVuSansCondensed.ttf")
	pdf.AddUTF8Font("d", "B", "DejaVuSansCondensed-Bold.ttf")
	pdf.AddUTF8Font("d", "I", "DejaVuSansCondensed-Oblique.ttf")
	pdf.SetAutoPageBreak(false, 0)
	return pdf
}

func output(t *testing.T, pdf *gofpdf.Fpdf) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := pdf.Output(&buf); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func addPicture(t *testing.T, pdf *gofpdf.Fpdf, name string, c color.Color, x, y, w, h float64) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 60, 80))
	for i := 0; i < 60*80; i++ {
		img.Set(i%60, i/60, c)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	opts := gofpdf.ImageOptions{ImageType: "PNG"}
	pdf.RegisterImageOptionsReader(name, opts, &buf)
	pdf.ImageOptions(name, x, y, w, h, false, opts, 0, "")
}

func convert(t *testing.T, pdf []byte) string {
	t.Helper()
	out, err := Convert(pdf, "fallback")
	if err != nil {
		t.Fatal(err)
	}
	dec := xml.NewDecoder(bytes.NewReader(out))
	for {
		if _, err := dec.Token(); err == io.EOF {
			break
		} else if err != nil {
			t.Fatalf("invalid XML: %v", err)
		}
	}
	return string(out)
}

func TestConvertBook(t *testing.T) {
	pdf := newPDF(t)
	pdf.SetTitle("Булки & чай", true)
	pdf.SetAuthor("Иван Петрович Сидоров", true)

	pdf.AddPage()
	addPicture(t, pdf, "cover", color.RGBA{200, 0, 0, 255}, 0, 0, 148, 210)

	for i := 1; i <= 4; i++ {
		pdf.AddPage()
		pdf.SetFont("d", "", 8)
		pdf.SetXY(10, 5)
		pdf.CellFormat(128, 5, "Булки и чай", "", 0, "C", false, 0, "")
		pdf.SetXY(10, 200)
		pdf.CellFormat(128, 5, fmt.Sprint(i+1), "", 0, "C", false, 0, "")

		pdf.SetXY(10, 20)
		pdf.SetFont("d", "B", 18)
		pdf.CellFormat(128, 12, fmt.Sprintf("Глава %d", i), "", 1, "C", false, 0, "")
		pdf.SetFont("d", "", 11)
		for j := 0; j < 3; j++ {
			pdf.MultiCell(128, 5, "       "+strings.Repeat(lorem, 3)+fmt.Sprintf("Конец%d%d.", i, j), "", "J", false)
		}
		if i == 1 {
			for _, s := range []string{
				"       Это был обык-", "новенный день, и кто-то пришёл. Снова кто-", "то стоял <там>.",
				"       — Привет!", "       — Пока!",
			} {
				pdf.CellFormat(128, 5, s, "", 1, "L", false, 0, "")
			}
			pdf.SetFont("d", "I", 11)
			pdf.CellFormat(128, 5, "       Курсив.", "", 1, "L", false, 0, "")
			addPicture(t, pdf, "pic", color.RGBA{0, 0, 200, 255}, 50, 150, 30, 40)
		}
	}
	out := convert(t, output(t, pdf))

	paragraph := regexp.MustCompile("<p>" + regexp.QuoteMeta(strings.Repeat(lorem, 3)) + `Конец\d\d\.</p>`)
	if n := len(paragraph.FindAllString(out, -1)); n != 12 {
		t.Errorf("got %d intact paragraphs, want 12", n)
	}
	for _, want := range []string{
		"<book-title>Булки &amp; чай</book-title>",
		"<first-name>Иван</first-name><middle-name>Петрович</middle-name><last-name>Сидоров</last-name>",
		`<coverpage><image l:href="#img1.jpg"/></coverpage>`,
		"<lang>ru</lang>",
		"<title><p>Глава 1</p></title>",
		"<title><p>Глава 4</p></title>",
		"<p>Это был обыкновенный день, и кто-то пришёл. Снова кто-то стоял &lt;там&gt;.</p>\n<p>— Привет!</p>\n<p>— Пока!</p>",
		"<p><emphasis>Курсив.</emphasis></p>\n<image l:href=\"#img2.jpg\"/>",
		`<binary id="img2.jpg" content-type="image/jpeg">`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s", want)
		}
	}
	if strings.Contains(out, "Булки и чай") {
		t.Error("running header was kept")
	}
	if m := regexp.MustCompile(`<p>\d+</p>`).FindString(out); m != "" {
		t.Errorf("page number was kept: %s", m)
	}
	if t.Failed() {
		t.Log(regexp.MustCompile(`(?s)<binary.*`).ReplaceAllString(out, ""))
	}
}

func TestParagraphContinuesOnNextPage(t *testing.T) {
	pdf := newPDF(t)
	pdf.SetFont("d", "", 11)
	pdf.AddPage()
	lines := pdf.SplitText(strings.Repeat(lorem, 6), 120)
	half := len(lines) / 2
	for i, l := range lines {
		if i == half {
			pdf.AddPage()
		}
		pdf.CellFormat(128, 5, l, "", 1, "L", false, 0, "")
	}
	out := convert(t, output(t, pdf))
	if want := "<p>" + strings.TrimSpace(strings.Repeat(lorem, 6)) + "</p>"; !strings.Contains(out, want) {
		t.Errorf("paragraph was split:\n%s", out)
	}
	if !strings.Contains(out, "<book-title>fallback</book-title>") {
		t.Error("fallback title was not used")
	}
}

func TestLayoutDetails(t *testing.T) {
	pdf := newPDF(t)
	pdf.SetFont("d", "", 11)
	pdf.AddPage()
	pdf.MultiCell(128, 5, strings.Repeat(lorem, 4), "", "J", false)
	pdf.Ln(5)
	pdf.SetX(30) // a narrow justified quote
	pdf.MultiCell(88, 5, strings.Repeat(lorem, 4)+"Цитата.", "", "J", false)
	pdf.Ln(5)
	pdf.CellFormat(4, 5, "•", "", 0, "L", false, 0, "")
	pdf.MultiCell(124, 5, strings.Repeat(lorem, 2)+"Пункт.", "", "J", false)
	pdf.TransformBegin()
	pdf.TransformRotate(90, 5, 150)
	pdf.Text(5, 150, "Водяной знак")
	pdf.TransformEnd()
	out := convert(t, output(t, pdf))
	for _, want := range []string{
		"<p>" + strings.Repeat(lorem, 4) + "Цитата.</p>",
		"<p>• " + strings.Repeat(lorem, 2) + "Пункт.</p>",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Водяной") {
		t.Error("rotated watermark was kept")
	}
}

func TestConvertErrors(t *testing.T) {
	scan := newPDF(t)
	scan.AddPage()
	addPicture(t, scan, "scan", color.White, 0, 0, 148, 210)

	locked := newPDF(t)
	locked.SetProtection(0, "user", "owner")
	locked.AddPage()

	if _, err := Convert(output(t, scan), ""); !errors.Is(err, ErrNoText) {
		t.Errorf("scan: got %v", err)
	}
	if _, err := Convert(output(t, locked), ""); !errors.Is(err, ErrPassword) {
		t.Errorf("password: got %v", err)
	}
	if _, err := Convert([]byte("not a pdf"), ""); err == nil {
		t.Error("garbage: got no error")
	}
}

func TestRepeatKey(t *testing.T) {
	key := func(text string, page int) string { return repeatKey(line{runs: []run{{text: text}}}, page) }
	if key("Page 7", 6) != key("Page 8", 7) {
		t.Error("page numbers on consecutive pages should match")
	}
	if key("Chapter 1", 2) == key("Chapter 2", 9) {
		t.Error("chapter titles should not match")
	}
	if key("* * *", 1) != "" {
		t.Error("separators should have no key")
	}
}

func TestParseAuthors(t *testing.T) {
	for in, want := range map[string]string{
		"":                       "[[{nickname }]]",
		"Homer":                  "[[{nickname Homer}]]",
		"Tolstoy, Leo":           "[[{first-name Leo} {last-name Tolstoy}]]",
		"Ann Lee, Bob Ray":       "[[{first-name Ann} {last-name Lee}] [{first-name Bob} {last-name Ray}]]",
		"Ann Lee; Bob Q. P. Ray": "[[{first-name Ann} {last-name Lee}] [{first-name Bob} {middle-name Q. P.} {last-name Ray}]]",
	} {
		if got := fmt.Sprint(parseAuthors(in)); got != want {
			t.Errorf("%q: got %s, want %s", in, got, want)
		}
	}
}

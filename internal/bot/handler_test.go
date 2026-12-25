package bot

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
	"github.com/jung-kurt/gofpdf"
)

// fakeTelegram answers Bot API calls and file downloads without a network.
type fakeTelegram struct {
	file        []byte
	downloadErr error
	sent        []string // request bodies of sendMessage and sendDocument
}

func (f *fakeTelegram) RoundTrip(r *http.Request) (*http.Response, error) {
	body := `{"ok":true,"result":{}}`
	switch {
	case strings.HasSuffix(r.URL.Path, "/getMe"):
		body = `{"ok":true,"result":{"id":1,"is_bot":true,"username":"test"}}`
	case strings.HasSuffix(r.URL.Path, "/getFile"):
		body = `{"ok":true,"result":{"file_id":"x","file_path":"x.pdf"}}`
	case strings.Contains(r.URL.Path, "/file/"):
		if f.downloadErr != nil {
			return nil, f.downloadErr
		}
		body = string(f.file)
	default:
		b, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		f.sent = append(f.sent, string(b))
	}
	return &http.Response{StatusCode: http.StatusOK, Status: "200 OK", Header: http.Header{}, Request: r,
		Body: io.NopCloser(strings.NewReader(body))}, nil
}

func sendPDF(t *testing.T, f *fakeTelegram, size int) string {
	t.Helper()
	old := http.DefaultTransport
	http.DefaultTransport = f
	t.Cleanup(func() { http.DefaultTransport = old })

	api, err := tgbotapi.NewBotAPI("SECRET")
	if err != nil {
		t.Fatal(err)
	}
	NewHandler(api).Handle(&tgbotapi.Message{
		From:     &tgbotapi.User{ID: 1, LanguageCode: "en"},
		Chat:     &tgbotapi.Chat{ID: 1},
		Document: &tgbotapi.Document{FileID: "x", FileName: "My book.PDF", FileSize: size},
	})
	return strings.Join(f.sent, "\n")
}

func TestHandlePDF(t *testing.T) {
	pdf := gofpdf.New("P", "mm", "A4", "")
	pdf.AddPage()
	pdf.SetFont("Times", "", 12)
	pdf.Cell(0, 10, "Hello, reader.")
	var buf bytes.Buffer
	if err := pdf.Output(&buf); err != nil {
		t.Fatal(err)
	}
	sent := sendPDF(t, &fakeTelegram{file: buf.Bytes()}, buf.Len())
	for _, want := range []string{`filename="My book.fb2"`, "<p>Hello, reader.</p>"} {
		if !strings.Contains(sent, want) {
			t.Errorf("missing %s in:\n%s", want, sent)
		}
	}
}

func TestHandlePDFTooLarge(t *testing.T) {
	if sent := sendPDF(t, &fakeTelegram{}, maxDownload+1); !strings.Contains(sent, "too+large") {
		t.Errorf("got %s", sent)
	}
}

func TestDownloadErrorHidesToken(t *testing.T) {
	sent := sendPDF(t, &fakeTelegram{downloadErr: errors.New("connection reset")}, 1)
	if !strings.Contains(sent, "connection+reset") || strings.Contains(sent, "SECRET") {
		t.Errorf("got %s", sent)
	}
}

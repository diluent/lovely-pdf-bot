// Package pdftofb2 converts text PDFs to FictionBook 2 e-books.
package pdftofb2

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
	"unicode"

	"github.com/klippa-app/go-pdfium"
	pdfiumerrors "github.com/klippa-app/go-pdfium/errors"
	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/webassembly"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"
)

var (
	// ErrNoText is returned for PDFs without a text layer, such as scans.
	ErrNoText = errors.New("PDF has no text layer")
	// ErrPassword is returned for PDFs that need a password to open.
	ErrPassword = errors.New("PDF is password-protected")
)

const (
	maxParallel   = 2                // conversions running at once, the rest wait
	convertLimit  = 3 * time.Minute  // per conversion, excluding the wait
	queueLimit    = 10 * time.Minute // how long a conversion may wait for its turn
	wasmPageLimit = 8192             // 64 KiB pages: 512 MiB per conversion
)

// pdfiumPool compiles PDFium on first use, which takes a second or two.
// PDFium runs as WebAssembly: no cgo, and untrusted PDFs stay in a sandbox
// without access to the host file system.
var pdfiumPool = sync.OnceValues(func() (pdfium.Pool, error) {
	return webassembly.Init(webassembly.Config{
		MaxTotal: maxParallel,
		FSConfig: wazero.NewFSConfig(), // the default mounts the host's root
		RuntimeConfig: wazero.NewRuntimeConfig().
			WithCoreFeatures(api.CoreFeaturesV2 | experimental.CoreFeaturesExceptionHandling).
			WithMemoryLimitPages(wasmPageLimit).
			WithCloseOnContextDone(true), // lets Kill interrupt a stuck call
	})
})

// Convert turns a PDF into an FB2 document. fallbackTitle is used when the PDF
// metadata has no usable title.
func Convert(data []byte, fallbackTitle string) ([]byte, error) {
	pool, err := pdfiumPool()
	if err != nil {
		return nil, fmt.Errorf("init pdfium: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), queueLimit)
	defer cancel()
	inst, err := pool.GetInstanceWithContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("wait for converter: %w", err)
	}

	type result struct {
		doc *document
		err error
	}
	done := make(chan result, 1)
	go func() {
		doc, err := extract(inst, data)
		done <- result{doc, err}
	}()

	var res result
	timer := time.NewTimer(convertLimit)
	defer timer.Stop()
	select {
	case res = <-done:
		_ = inst.Close()
	case <-timer.C:
		_ = inst.Kill()
		return nil, fmt.Errorf("conversion took longer than %v", convertLimit)
	}

	if res.err != nil {
		if errors.Is(res.err, pdfiumerrors.ErrPassword) {
			return nil, ErrPassword
		}
		return nil, res.err
	}
	if !res.doc.hasText() {
		return nil, ErrNoText
	}
	return render(res.doc, fallbackTitle)
}

func (d *document) hasText() bool {
	for _, p := range d.pages {
		for _, l := range p.lines {
			for _, r := range l.text() {
				if unicode.IsLetter(r) {
					return true
				}
			}
		}
	}
	return false
}

func pageRequest(doc *document, index int) requests.Page {
	return requests.Page{ByIndex: &requests.PageByIndex{Document: doc.ref, Index: index}}
}

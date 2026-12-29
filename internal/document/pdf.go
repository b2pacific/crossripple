package document

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/klippa-app/go-pdfium"
	pdferrors "github.com/klippa-app/go-pdfium/errors"
	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/webassembly"
)

// PDFium runs as WebAssembly, so a bad file cannot reach the memory of this
// program. It needs a second to start, so that waits for the first PDF.
var (
	pool = sync.OnceValues(func() (pdfium.Pool, error) {
		return webassembly.Init(webassembly.Config{MinIdle: 0, MaxIdle: 1, MaxTotal: 1})
	})
	one sync.Mutex
)

func pdf(b []byte) (string, error) {
	p, err := pool()
	if err != nil {
		return "", err
	}
	one.Lock()
	defer one.Unlock()
	in, err := p.GetInstance(time.Minute)
	if err != nil {
		return "", err
	}
	defer in.Close() //nolint:errcheck // only read
	doc, err := in.OpenDocument(&requests.OpenDocument{File: &b})
	if errors.Is(err, pdferrors.ErrPassword) {
		return "", errors.New("it needs a password")
	}
	if err != nil {
		return "", fmt.Errorf("it is damaged: %w", err)
	}
	pages, err := in.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: doc.Document})
	if err != nil {
		return "", err
	}
	var out strings.Builder
	for i := range pages.PageCount {
		t, err := in.GetPageText(&requests.GetPageText{Page: requests.Page{ByIndex: &requests.PageByIndex{Document: doc.Document, Index: i}}})
		if err != nil {
			return "", fmt.Errorf("page %d: %w", i+1, err)
		}
		if strings.TrimSpace(t.Text) != "" {
			out.WriteString(title(1, fmt.Sprintf("Page %d", i+1)) + t.Text)
		}
		if out.Len() > Most {
			break
		}
	}
	if out.Len() == 0 {
		return "", errors.New("it has no text, so it is probably a scan")
	}
	return out.String(), nil
}

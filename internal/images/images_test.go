package images

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color" //nolint:misspell // standard library name
	"image/jpeg"
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func encodePNG(w, h int) []byte {
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := 0; x < w; x++ {
		m.Set(x, 0, color.RGBA{200, 10, 10, 255}) //nolint:misspell // standard library name
	}
	var b bytes.Buffer
	_ = png.Encode(&b, m)
	return b.Bytes()
}

func encodeJPEG(w, h int) []byte {
	var b bytes.Buffer
	_ = jpeg.Encode(&b, image.NewRGBA(image.Rect(0, 0, w, h)), nil)
	return b.Bytes()
}

// a minimal valid 1x1 lossless WebP
var tinyWebP = []byte{
	0x52, 0x49, 0x46, 0x46, 0x1a, 0x00, 0x00, 0x00, 0x57, 0x45, 0x42, 0x50, 0x56, 0x50, 0x38, 0x4c,
	0x0d, 0x00, 0x00, 0x00, 0x2f, 0x00, 0x00, 0x00, 0x10, 0x07, 0x10, 0x11, 0x11, 0x88, 0x88, 0xfe,
	0x07, 0x00,
}

// newFetcher serves h over TLS and maps every host to it.
func newFetcher(t *testing.T, h http.Handler) *Fetcher {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: pool, ServerName: "example.com"},
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", srv.Listener.Addr().String())
		},
	}
	return New(Options{Transport: tr, MinInterval: 1})
}

func serve(body []byte) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) })
}

const okURL = "https://wolt-menu-images-cdn.wolt.com/a/b.jpg?secret=abc"

func TestRefusesForeignURLs(t *testing.T) {
	f := New(Options{})
	for _, u := range []string{
		"http://wolt-menu-images-cdn.wolt.com/a.jpg",
		"https://evil.example/a.jpg",
		"https://wolt-menu-images-cdn.wolt.com.evil.example/a.jpg",
		"https://user:pw@imageproxy.wolt.com/a.jpg",
		"https://imageproxy.wolt.com:8443/a.jpg",
		"file:///etc/passwd",
		"",
	} {
		if _, err := f.Fetch(context.Background(), u); err == nil {
			t.Errorf("%q accepted", u)
		}
	}
}

func TestAcceptsBothHosts(t *testing.T) {
	for _, h := range []string{"wolt-menu-images-cdn.wolt.com", "imageproxy.wolt.com"} {
		if err := ValidateURL("https://" + h + "/x"); err != nil {
			t.Errorf("%s: %v", h, err)
		}
	}
}

func TestDownscalesKeepingAspectAndNeverUpscales(t *testing.T) {
	cases := []struct {
		name string
		data []byte
		w, h int
	}{
		{"wide png", encodePNG(1024, 256), 512, 128},
		{"tall jpeg", encodeJPEG(300, 1500), 102, 512},
		{"small stays", encodePNG(40, 30), 40, 30},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			img, err := newFetcher(t, serve(c.data)).Fetch(context.Background(), okURL)
			if err != nil {
				t.Fatal(err)
			}
			if img.MIMEType != "image/jpeg" || img.Width != c.w || img.Height != c.h {
				t.Fatalf("got %s %dx%d", img.MIMEType, img.Width, img.Height)
			}
			cfg, err := jpeg.DecodeConfig(bytes.NewReader(img.Data))
			if err != nil || cfg.Width != c.w || cfg.Height != c.h {
				t.Fatalf("bytes are not the reported jpeg: %v %+v", err, cfg)
			}
		})
	}
}

func TestAcceptsWebP(t *testing.T) {
	img, err := newFetcher(t, serve(tinyWebP)).Fetch(context.Background(), okURL)
	if err != nil || img.Width != 1 {
		t.Fatalf("%v %+v", err, img.Width)
	}
}

func TestFormatIsSniffedNotTrustedFromHeader(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write([]byte("<html>not an image</html>"))
	})
	if _, err := newFetcher(t, h).Fetch(context.Background(), okURL); err == nil {
		t.Fatal("html accepted")
	}
}

func TestRefusesOver2MB(t *testing.T) {
	big := append(encodePNG(10, 10), make([]byte, 2<<20)...)
	if _, err := newFetcher(t, serve(big)).Fetch(context.Background(), okURL); err == nil {
		t.Fatal("oversize accepted")
	}
}

// pngHeader is the PNG signature and IHDR chunk alone: enough for image.DecodeConfig, no pixels.
func pngHeader(w, h uint32) []byte {
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], w)
	binary.BigEndian.PutUint32(ihdr[4:], h)
	ihdr[8], ihdr[9] = 8, 0 // 8-bit grayscale
	chunk := append([]byte("IHDR"), ihdr...)
	out := append([]byte("\x89PNG\r\n\x1a\n"), 0, 0, 0, 13)
	out = append(out, chunk...)
	return binary.BigEndian.AppendUint32(out, crc32.ChecksumIEEE(chunk))
}

func TestPixelCapIsFourMegapixels(t *testing.T) {
	// 2000x2000 is exactly 4 MP, 2001x2000 is over.
	// Only the header is checked, so nothing is decoded or resized.
	if _, err := checkHeader(pngHeader(2000, 2000)); err != nil {
		t.Fatalf("4 MP refused: %v", err)
	}
	if _, err := checkHeader(pngHeader(2001, 2000)); err == nil {
		t.Fatal("over 4 MP accepted")
	}
}

func TestOnlyOnePictureIsHandledAtATimeAcrossFetchers(t *testing.T) {
	var now, peak atomic.Int32
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := now.Add(1)
		for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		time.Sleep(20 * time.Millisecond)
		now.Add(-1)
		_, _ = w.Write(encodePNG(10, 10))
	})
	a, b := newFetcher(t, h), newFetcher(t, h)
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		f := a
		if i%2 == 1 {
			f = b
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := f.Fetch(context.Background(), okURL); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if peak.Load() != 1 {
		t.Fatalf("%d pictures in flight at once", peak.Load())
	}
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	hit := false
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/final" {
			hit = true
			_, _ = w.Write(encodePNG(5, 5))
			return
		}
		http.Redirect(w, r, "/final", http.StatusFound)
	})
	if _, err := newFetcher(t, h).Fetch(context.Background(), okURL); err == nil || hit {
		t.Fatalf("redirect followed: err=%v hit=%v", err, hit)
	}
}

func TestErrorsNeverLeakQuery(t *testing.T) {
	f := newFetcher(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "no", http.StatusNotFound)
	}))
	closed := New(Options{Transport: roundTripFail{}, MinInterval: 1})
	for _, ff := range []*Fetcher{f, closed} {
		_, err := ff.Fetch(context.Background(), okURL)
		if err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatalf("err = %v", err)
		}
	}
}

type roundTripFail struct{}

func (roundTripFail) RoundTrip(r *http.Request) (*http.Response, error) {
	return nil, &net.OpError{Op: "dial", Err: errString("boom " + r.URL.String())}
}

type errString string

func (e errString) Error() string { return string(e) }

package session

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// The model sheets are read by several goroutines at once (readSheets), each asking its provider's catalogue: endpoints whose
// catalogue cannot be read are noted from all of them together without a race.
func TestCatalogueIsSafeForConcurrentUse(t *testing.T) {
	s := &Session{opts: Options{Home: t.TempDir()}}
	var bases []string
	for range 8 {
		srv := httptest.NewServer(http.NotFoundHandler())
		t.Cleanup(srv.Close)
		bases = append(bases, srv.URL)
	}
	var wg sync.WaitGroup
	for _, base := range bases {
		for range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				s.catalogue(context.Background(), base, "acme/m")
				s.planWindow(context.Background(), base, "acme/m")
			}()
		}
	}
	wg.Wait()
	for _, base := range bases {
		if s.catalogue(context.Background(), base, "acme/m") != nil {
			t.Fatalf("%s lists models", base)
		}
	}
}

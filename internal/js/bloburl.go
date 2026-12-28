package js

import (
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/dop251/goja"
)

// blob: URLs (File API, "blob URL store").
//
// URL.createObjectURL registers a Blob's bytes under a fresh URL and
// URL.revokeObjectURL drops it. Like a data: URL, one is never a network request:
// fetch and XHR settle from the store (localFetch) and every script-loading path
// reads it through scriptDo, under the same CSP check and byte budget as a data:
// script. The store belongs to one runtime, so a URL means nothing to another
// render, and an unknown or revoked one is a load failure rather than a request.

var errBlobURL = errors.New("blob: URL not found (never created here, or revoked)")

func isBlobURL(u string) bool {
	return len(u) >= 5 && strings.EqualFold(u[:5], "blob:")
}

type blobEntry struct {
	body []byte // never written after registration
	mime string
	// revoked hides the entry from fetch and XHR at once. Its bytes go with the
	// next loop job (installBlobURLs), so that a load the revoking task had already
	// asked for still finds them: import() reaches the engine one microtask late,
	// because it is lowered to Promise.resolve().then(...).
	revoked bool
	// claimed marks an entry a script load has started on. The load reads the store
	// off the loop, after the page may already have revoked the URL (insert the
	// script, revoke — the usual idiom), so a claimed entry is never dropped.
	claimed bool
}

// blobStore is a runtime's blob URL store. Written on the loop goroutine, read
// from script loads off it. The zero value is an empty store.
type blobStore struct {
	mu      sync.Mutex
	seq     int
	entries map[string]*blobEntry
}

// blobKey strips the fragment, which is not part of the store's key.
func blobKey(u string) string {
	u, _, _ = strings.Cut(u, "#")
	return u
}

// nextURL mints a URL for origin. The UUID is a counter: the store is private to
// the runtime, so nothing is gained by making it unguessable, and the same page
// renders to the same output every time.
func (s *blobStore) nextURL(origin string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	return fmt.Sprintf("blob:%s/00000000-0000-4000-8000-%012x", origin, s.seq)
}

func (s *blobStore) put(u string, body []byte, mime string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.entries == nil {
		s.entries = make(map[string]*blobEntry)
	}
	s.entries[u] = &blobEntry{body: body, mime: mime}
}

// get returns the bytes behind u. A script load may still read a revoked entry
// that has not been dropped (see blobEntry); nothing else may.
func (s *blobStore) get(u string, script bool) (body []byte, mime string, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[blobKey(u)]
	if !ok || (e.revoked && !script) {
		return nil, "", false
	}
	return e.body, e.mime, true
}

// claim keeps u loadable past a revocation; a no-op for any other URL.
func (s *blobStore) claim(u string) {
	if !isBlobURL(u) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.entries[blobKey(u)]; ok {
		e.claimed = true
	}
}

func (s *blobStore) revoke(u string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.entries[u]; ok {
		e.revoked = true
	}
}

// drop frees a revoked entry unless a script load has claimed it.
func (s *blobStore) drop(u string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.entries[u]; ok && e.revoked && !e.claimed {
		delete(s.entries, u)
	}
}

// installBlobURLs exposes __unblinkBlobURL {create(bytes?, type?), revoke(url)} to
// the API prelude, which builds URL.createObjectURL/revokeObjectURL on it and
// deletes the global. create without bytes mints a URL that is not in the store.
func (b *bridge) installBlobURLs() {
	o := b.vm.NewObject()
	_ = o.Set("create", func(call goja.FunctionCall) goja.Value {
		origin := "null"
		if b.base != nil && isHTTPScheme(b.base.Scheme) {
			origin = originString(b.base)
		}
		u := b.blobs.nextURL(origin)
		// The prelude passes a buffer it has just copied out of the Blob, so the
		// store may keep it.
		if ab, ok := call.Argument(0).Export().(goja.ArrayBuffer); ok {
			b.blobs.put(u, ab.Bytes(), call.Argument(1).String())
		}
		return b.vm.ToValue(u)
	})
	_ = o.Set("revoke", func(call goja.FunctionCall) goja.Value {
		u := call.Argument(0).String()
		b.blobs.revoke(u)
		b.loop.RunOnLoop(func(*goja.Runtime) { b.blobs.drop(u) })
		return goja.Undefined()
	})
	_ = b.vm.Set("__unblinkBlobURL", o)
}

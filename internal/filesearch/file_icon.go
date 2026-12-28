package filesearch

import (
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"fancun/internal/contracts"
)

const (
	fileIconPathPrefix      = "/fancun-file-icons/"
	fileIconNegativeCacheTT = 60 * time.Second
)

type fileIconResolver func(path string, size int) ([]byte, error)

type iconCacheEntry struct {
	identity string
	key      string
	pngBytes []byte
}

type iconFlight struct {
	done  chan struct{}
	asset *contracts.IconAsset
}

type FileIconStore struct {
	mu          sync.Mutex
	resolver    fileIconResolver
	byIdentity  map[string]*list.Element
	byKey       map[string]*list.Element
	lru         *list.List
	failedAt    map[string]time.Time
	inflight    map[string]*iconFlight
	maxEntries  int
	now         func() time.Time
	negativeTTL time.Duration
}

func NewFileIconStore() *FileIconStore {
	return newFileIconStoreWithResolver(resolveWindowsShellIconPNG)
}

func newFileIconStoreWithResolver(resolver fileIconResolver) *FileIconStore {
	return &FileIconStore{
		resolver:    resolver,
		byIdentity:  make(map[string]*list.Element),
		byKey:       make(map[string]*list.Element),
		lru:         list.New(),
		failedAt:    make(map[string]time.Time),
		inflight:    make(map[string]*iconFlight),
		maxEntries:  512,
		now:         time.Now,
		negativeTTL: fileIconNegativeCacheTT,
	}
}

// LookupCached returns a previously cached icon asset without invoking the OS shell resolver.
func (s *FileIconStore) LookupCached(path string, isDirectory bool) *contracts.IconAsset {
	if s == nil || strings.TrimSpace(path) == "" {
		return nil
	}
	identity := fileIconIdentity(path, isDirectory)
	s.mu.Lock()
	defer s.mu.Unlock()
	if elem, ok := s.byIdentity[identity]; ok {
		s.lru.MoveToFront(elem)
		return fileIconAsset(elem.Value.(*iconCacheEntry).key)
	}
	return nil
}

func (s *FileIconStore) Resolve(path string, isDirectory bool) *contracts.IconAsset {
	if s == nil || s.resolver == nil || strings.TrimSpace(path) == "" {
		return nil
	}
	identity := fileIconIdentity(path, isDirectory)

	s.mu.Lock()
	if elem, ok := s.byIdentity[identity]; ok {
		s.lru.MoveToFront(elem)
		key := elem.Value.(*iconCacheEntry).key
		s.mu.Unlock()
		return fileIconAsset(key)
	}
	if failedAt, ok := s.failedAt[identity]; ok {
		if s.now().Sub(failedAt) < s.negativeTTL {
			s.mu.Unlock()
			return nil
		}
		delete(s.failedAt, identity)
	}
	if flight, ok := s.inflight[identity]; ok {
		s.mu.Unlock()
		<-flight.done
		return flight.asset
	}
	flight := &iconFlight{done: make(chan struct{})}
	s.inflight[identity] = flight
	s.mu.Unlock()

	pngBytes, err := s.resolver(path, 48)
	var resolved *contracts.IconAsset

	s.mu.Lock()
	delete(s.inflight, identity)
	if err != nil || len(pngBytes) == 0 {
		s.failedAt[identity] = s.now()
		if len(s.failedAt) > s.maxEntries*2 {
			s.pruneNegativeLocked()
		}
	} else {
		delete(s.failedAt, identity)
		if existing, ok := s.byIdentity[identity]; ok {
			s.lru.MoveToFront(existing)
			resolved = fileIconAsset(existing.Value.(*iconCacheEntry).key)
		} else {
			digest := sha256.Sum256(append([]byte(identity+"\x00"), pngBytes...))
			key := hex.EncodeToString(digest[:])
			entry := &iconCacheEntry{
				identity: identity,
				key:      key,
				pngBytes: append([]byte(nil), pngBytes...),
			}
			elem := s.lru.PushFront(entry)
			s.byIdentity[identity] = elem
			s.byKey[key] = elem
			for s.lru.Len() > s.maxEntries {
				oldest := s.lru.Back()
				if oldest == nil {
					break
				}
				s.lru.Remove(oldest)
				evicted := oldest.Value.(*iconCacheEntry)
				delete(s.byIdentity, evicted.identity)
				delete(s.byKey, evicted.key)
			}
			resolved = fileIconAsset(key)
		}
	}
	flight.asset = resolved
	close(flight.done)
	s.mu.Unlock()
	return resolved
}

func (s *FileIconStore) pruneNegativeLocked() {
	now := s.now()
	for id, ts := range s.failedAt {
		if now.Sub(ts) >= s.negativeTTL {
			delete(s.failedAt, id)
		}
	}
}

func (s *FileIconStore) AssetHandler(next http.Handler) http.Handler {
	if next == nil {
		next = http.NotFoundHandler()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, fileIconPathPrefix) {
			next.ServeHTTP(w, r)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		key := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, fileIconPathPrefix), ".png")
		if !validFileIconKey(key) || r.URL.Path != fileIconPathPrefix+key+".png" {
			http.NotFound(w, r)
			return
		}
		s.mu.Lock()
		var asset []byte
		if elem, ok := s.byKey[key]; ok {
			// pngBytes is immutable once inserted; no defensive copy needed.
			asset = elem.Value.(*iconCacheEntry).pngBytes
		}
		s.mu.Unlock()
		if len(asset) == 0 {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "private, max-age=86400, immutable")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.Method == http.MethodGet {
			_, _ = w.Write(asset)
		}
	})
}

func (s *FileIconStore) PNGByKey(key string) ([]byte, bool) {
	if s == nil || !validFileIconKey(key) {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if elem, ok := s.byKey[key]; ok {
		asset := elem.Value.(*iconCacheEntry).pngBytes
		if len(asset) > 0 {
			return asset, true
		}
	}
	return nil, false
}

func fileIconIdentity(path string, isDirectory bool) string {
	if isDirectory {
		return "directory"
	}
	extension := strings.ToLower(filepath.Ext(path))
	switch extension {
	case ".exe", ".lnk", ".ico":
		return "path:" + strings.ToLower(filepath.Clean(path))
	case "":
		return "file"
	default:
		return "extension:" + extension
	}
}

func fileIconAsset(key string) *contracts.IconAsset {
	return &contracts.IconAsset{URL: fileIconPathPrefix + key + ".png", CacheKey: key, Kind: "windows-shell"}
}

func validFileIconKey(key string) bool {
	if len(key) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(key)
	return err == nil
}

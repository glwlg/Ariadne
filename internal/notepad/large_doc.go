package notepad

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"
)

const (
	// LargeFileThresholdBytes switches files above 32 MB onto the zero-copy mmap engine,
	// allowing files up to 32 MB to enjoy full ui/editor rope-buffer editing.
	LargeFileThresholdBytes int64 = 32 * 1024 * 1024

	// lineIndexStride stores 1 uint64 byte offset every 64 lines (~375 KB for 3 million lines).
	lineIndexStride = 64

	// initialSyncIndexBytes indexes the first 4 MB synchronously (< 1 ms) so the window opens immediately.
	initialSyncIndexBytes = 4 * 1024 * 1024

	// bgIndexChunkBytes scans the remainder in 16 MB chunks on a background goroutine.
	bgIndexChunkBytes = 16 * 1024 * 1024

	// maxLineDisplayBytes guards against single-line minified 50 MB blobs freezing layout.
	maxLineDisplayBytes = 16 * 1024

	// maxLargeSearchMatches caps match storage to keep memory tiny even on repetitive patterns.
	maxLargeSearchMatches = 10000
)

type LargeSearchMatch struct {
	Line       int // 0-based line index
	ByteOffset int64
	StartRune  int // rune start within decoded line
	EndRune    int // rune end within decoded line
}

// mappedHandle reference-counts an OS mmap view so background indexers, concurrent searches,
// and streaming saves never suffer a use-after-unmap race, while Save/Close/Rename can await
// deterministic unmapping before replacing or renaming the underlying file on Windows.
type mappedHandle struct {
	mf   *mappedFile
	refs atomic.Int32
	done chan struct{}
}

func newMappedHandle(mf *mappedFile) *mappedHandle {
	h := &mappedHandle{
		mf:   mf,
		done: make(chan struct{}),
	}
	h.refs.Store(1)
	return h
}

func (h *mappedHandle) Retain() bool {
	if h == nil {
		return false
	}
	for {
		n := h.refs.Load()
		if n <= 0 {
			return false
		}
		if h.refs.CompareAndSwap(n, n+1) {
			return true
		}
	}
}

func (h *mappedHandle) Release() error {
	if h == nil {
		return nil
	}
	if h.refs.Add(-1) == 0 {
		err := h.mf.Close()
		close(h.done)
		return err
	}
	return nil
}

func (h *mappedHandle) WaitClosed() {
	if h == nil {
		return
	}
	<-h.done
}

func (h *mappedHandle) Bytes() []byte {
	if h == nil || h.mf == nil {
		return nil
	}
	return h.mf.Bytes()
}

// LargeDoc provides zero-copy mmap access, sparse O(1) line indexing, fast chunked
// search, on-the-fly encoding decoding, and streaming line edits for 32MB-500MB+ files.
type LargeDoc struct {
	saveMu sync.Mutex // serializes Save / SaveCopy / Rename
	mu     sync.RWMutex

	path           string
	mh             *mappedHandle
	size           int64
	bomLen         int
	sourceEncoding Encoding // encoding of the currently mapped bytes on disk
	targetEncoding Encoding // encoding requested when saving
	sourceEOL      EOL      // EOL detected on disk
	eol            EOL      // target EOL when saving
	utf16          bool     // true iff sourceEncoding is UTF-16 LE/BE
	utf16BE        bool     // true iff sourceEncoding is UTF-16 BE
	checkpoints    []int64  // byte offset of line 0, 64, 128, ...
	indexedLines   int      // number of indexed lines so far (>= 1)
	indexedBytes   int64
	indexingDone   bool
	closed         bool

	// Per-line sparse edits overlay (0-based line -> replacement LF-free text)
	edits map[int]string

	cancelBg context.CancelFunc
	bgDone   chan struct{}
	onUpdate func()

	searchMu      sync.Mutex
	nextSearchID  uint64
	searchCancels map[uint64]context.CancelFunc

	lineCountAtomic atomic.Int64
	indexDoneAtomic atomic.Bool
}

// OpenLargeDoc maps path read-only, sniffs encoding/EOL from the first 64 KB,
// indexes the initial window synchronously (< 1 ms), and finishes indexing in background.
func OpenLargeDoc(path string, onUpdate func()) (*LargeDoc, error) {
	mf, err := openMappedFile(path)
	if err != nil {
		return nil, err
	}
	raw := mf.Bytes()
	enc, eol, bomLen := sniffEncodingAndEOL(raw)

	doc := &LargeDoc{
		path:           path,
		mh:             newMappedHandle(mf),
		size:           int64(len(raw)),
		bomLen:         bomLen,
		sourceEncoding: enc,
		targetEncoding: enc,
		sourceEOL:      eol,
		eol:            eol,
		utf16:          enc == EncodingUTF16LE || enc == EncodingUTF16BE,
		utf16BE:        enc == EncodingUTF16BE,
		edits:          make(map[int]string),
		searchCancels:  make(map[uint64]context.CancelFunc),
		onUpdate:       onUpdate,
	}
	doc.mu.Lock()
	doc.startIndexingLocked()
	doc.mu.Unlock()
	return doc, nil
}

func bomLenFor(raw []byte, enc Encoding) int {
	switch NormalizeEncoding(enc) {
	case EncodingUTF8BOM:
		if len(raw) >= 3 && raw[0] == 0xEF && raw[1] == 0xBB && raw[2] == 0xBF {
			return 3
		}
	case EncodingUTF16LE:
		if len(raw) >= 2 && raw[0] == 0xFF && raw[1] == 0xFE {
			return 2
		}
	case EncodingUTF16BE:
		if len(raw) >= 2 && raw[0] == 0xFE && raw[1] == 0xFF {
			return 2
		}
	}
	return 0
}

func sniffEncodingAndEOL(raw []byte) (Encoding, EOL, int) {
	if len(raw) == 0 {
		return EncodingUTF8, EOLCRLF, 0
	}
	sampleLen := len(raw)
	truncated := false
	if sampleLen > 64*1024 {
		sampleLen = 64 * 1024
		truncated = true
	}
	sample := raw[:sampleLen]

	switch {
	case len(raw) >= 3 && raw[0] == 0xEF && raw[1] == 0xBB && raw[2] == 0xBF:
		return EncodingUTF8BOM, detectEOLBytes(sample[3:]), 3
	case len(raw) >= 2 && raw[0] == 0xFF && raw[1] == 0xFE:
		return EncodingUTF16LE, detectEOLUTF16(sample[2:], false), 2
	case len(raw) >= 2 && raw[0] == 0xFE && raw[1] == 0xFF:
		return EncodingUTF16BE, detectEOLUTF16(sample[2:], true), 2
	}

	if looksLikeBinary(sample) {
		return EncodingUTF8, detectEOLBytes(sample), 0
	}

	// Trim potential truncated trailing UTF-8 sequence at the 64 KB sample boundary.
	checkSample := sample
	if truncated {
		for trim := 0; trim < 4 && len(checkSample) > 0; trim++ {
			if utf8.Valid(checkSample) {
				break
			}
			checkSample = checkSample[:len(checkSample)-1]
		}
	}
	if utf8.Valid(checkSample) {
		return EncodingUTF8, detectEOLBytes(sample), 0
	}
	if looksLikeGBK(sample, truncated) {
		return EncodingGBK, detectEOLBytes(sample), 0
	}
	return EncodingLatin1, detectEOLBytes(sample), 0
}

func detectEOLBytes(b []byte) EOL {
	var hasCRLF, hasLF, hasCR bool
	for i := 0; i < len(b); i++ {
		switch b[i] {
		case '\r':
			if i+1 < len(b) && b[i+1] == '\n' {
				hasCRLF = true
				i++
			} else {
				hasCR = true
			}
		case '\n':
			hasLF = true
		}
		kinds := 0
		if hasCRLF {
			kinds++
		}
		if hasLF {
			kinds++
		}
		if hasCR {
			kinds++
		}
		if kinds > 1 {
			return EOLMixed
		}
	}
	switch {
	case hasCRLF:
		return EOLCRLF
	case hasLF:
		return EOLLF
	case hasCR:
		return EOLCR
	default:
		return EOLCRLF
	}
}

func detectEOLUTF16(b []byte, bigEndian bool) EOL {
	var hasCRLF, hasLF, hasCR bool
	readU16 := func(off int) uint16 {
		if bigEndian {
			return uint16(b[off])<<8 | uint16(b[off+1])
		}
		return uint16(b[off+1])<<8 | uint16(b[off])
	}
	for i := 0; i+1 < len(b); i += 2 {
		code := readU16(i)
		switch code {
		case '\r':
			if i+3 < len(b) && readU16(i+2) == '\n' {
				hasCRLF = true
				i += 2
			} else {
				hasCR = true
			}
		case '\n':
			hasLF = true
		}
		kinds := 0
		if hasCRLF {
			kinds++
		}
		if hasLF {
			kinds++
		}
		if hasCR {
			kinds++
		}
		if kinds > 1 {
			return EOLMixed
		}
	}
	switch {
	case hasCRLF:
		return EOLCRLF
	case hasLF:
		return EOLLF
	case hasCR:
		return EOLCR
	default:
		return EOLCRLF
	}
}

func (d *LargeDoc) cancelActiveSearches() {
	d.searchMu.Lock()
	cancels := make([]context.CancelFunc, 0, len(d.searchCancels))
	for _, fn := range d.searchCancels {
		cancels = append(cancels, fn)
	}
	d.searchMu.Unlock()
	for _, fn := range cancels {
		fn()
	}
}

func (d *LargeDoc) registerSearchCancel(cancel context.CancelFunc) uint64 {
	d.searchMu.Lock()
	if d.searchCancels == nil {
		d.searchCancels = make(map[uint64]context.CancelFunc)
	}
	d.nextSearchID++
	id := d.nextSearchID
	d.searchCancels[id] = cancel
	d.searchMu.Unlock()
	return id
}

func (d *LargeDoc) unregisterSearchCancel(id uint64) {
	d.searchMu.Lock()
	delete(d.searchCancels, id)
	d.searchMu.Unlock()
}

func (d *LargeDoc) stopBackgroundIndexLocked() {
	if d.cancelBg == nil && d.bgDone == nil {
		return
	}
	cancel := d.cancelBg
	done := d.bgDone
	d.cancelBg = nil
	d.bgDone = nil
	d.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
	d.mu.Lock()
}

func (d *LargeDoc) startIndexingLocked() {
	d.stopBackgroundIndexLocked()
	if d.closed {
		return
	}

	startOff := int64(d.bomLen)
	if startOff > d.size {
		startOff = d.size
	}
	d.checkpoints = []int64{startOff}
	d.indexedLines = 1
	d.indexedBytes = startOff
	d.indexingDone = false
	d.indexDoneAtomic.Store(false)

	if d.mh == nil || len(d.mh.Bytes()) == 0 {
		d.indexingDone = true
		d.lineCountAtomic.Store(1)
		d.indexDoneAtomic.Store(true)
		return
	}

	raw := d.mh.Bytes()
	syncEnd := startOff + initialSyncIndexBytes
	if syncEnd > int64(len(raw)) {
		syncEnd = int64(len(raw))
	}
	d.indexRangeLocked(raw, startOff, syncEnd)
	d.lineCountAtomic.Store(int64(d.indexedLines))

	if d.indexedBytes >= int64(len(raw)) {
		d.indexingDone = true
		d.indexDoneAtomic.Store(true)
		return
	}

	if !d.mh.Retain() {
		return
	}
	h := d.mh
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	d.cancelBg = cancel
	d.bgDone = done

	go d.runBackgroundIndex(ctx, done, h)
}

func (d *LargeDoc) runBackgroundIndex(ctx context.Context, done chan struct{}, h *mappedHandle) {
	defer close(done)
	defer func() { _ = h.Release() }()

	raw := h.Bytes()
	for {
		if ctx.Err() != nil {
			return
		}
		d.mu.RLock()
		if d.closed || d.mh != h {
			d.mu.RUnlock()
			return
		}
		pos := d.indexedBytes
		utf16 := d.utf16
		utf16BE := d.utf16BE
		curLines := d.indexedLines
		d.mu.RUnlock()

		if pos >= int64(len(raw)) {
			d.mu.Lock()
			var cb func()
			if !d.closed && d.mh == h {
				d.indexingDone = true
				d.indexDoneAtomic.Store(true)
				cb = d.onUpdate
			}
			d.mu.Unlock()
			if cb != nil {
				cb()
			}
			return
		}

		end := pos + bgIndexChunkBytes
		if end > int64(len(raw)) {
			end = int64(len(raw))
		}
		if utf16 && (end-pos)%2 != 0 && end < int64(len(raw)) {
			end++
		}

		// Scan outside the lock using retained mappedHandle so UI scrolling stays 100% unblocked
		// and mmap memory can NEVER be unmapped while scanning.
		var newCheckpoints []int64
		addedLines := 0
		if utf16 {
			newCheckpoints, addedLines = scanCheckpointsUTF16(raw, pos, end, curLines, utf16BE)
		} else {
			newCheckpoints, addedLines = scanCheckpointsByte(raw, pos, end, curLines)
		}

		if ctx.Err() != nil {
			return
		}

		d.mu.Lock()
		if d.closed || d.mh != h {
			d.mu.Unlock()
			return
		}
		d.checkpoints = append(d.checkpoints, newCheckpoints...)
		d.indexedLines += addedLines
		d.indexedBytes = end
		d.lineCountAtomic.Store(int64(d.indexedLines))
		if d.indexedBytes >= int64(len(raw)) {
			d.indexingDone = true
			d.indexDoneAtomic.Store(true)
		}
		cb := d.onUpdate
		d.mu.Unlock()

		if cb != nil {
			cb()
		}
	}
}

func (d *LargeDoc) indexRangeLocked(raw []byte, start, end int64) {
	if d.utf16 && (end-start)%2 != 0 && end < int64(len(raw)) {
		end++
	}
	var cps []int64
	var added int
	if d.utf16 {
		cps, added = scanCheckpointsUTF16(raw, start, end, d.indexedLines, d.utf16BE)
	} else {
		cps, added = scanCheckpointsByte(raw, start, end, d.indexedLines)
	}
	d.checkpoints = append(d.checkpoints, cps...)
	d.indexedLines += added
	d.indexedBytes = end
}

// scanCheckpointsByte uses stdlib AVX2 bytes.IndexByte to index newlines at memory bandwidth speed.
func scanCheckpointsByte(raw []byte, start, end int64, currentLineCount int) ([]int64, int) {
	var cps []int64
	lineIdx := currentLineCount - 1 // 0-based index of the current open line
	added := 0
	pos := start
	for pos < end {
		idx := bytes.IndexByte(raw[pos:end], '\n')
		if idx < 0 {
			break
		}
		nextLineStart := pos + int64(idx) + 1
		lineIdx++
		added++
		if lineIdx%lineIndexStride == 0 {
			cps = append(cps, nextLineStart)
		}
		pos = nextLineStart
	}
	return cps, added
}

func scanCheckpointsUTF16(raw []byte, start, end int64, currentLineCount int, bigEndian bool) ([]int64, int) {
	var cps []int64
	lineIdx := currentLineCount - 1
	added := 0
	for pos := start; pos+1 < end; pos += 2 {
		var code uint16
		if bigEndian {
			code = uint16(raw[pos])<<8 | uint16(raw[pos+1])
		} else {
			code = uint16(raw[pos+1])<<8 | uint16(raw[pos])
		}
		if code == '\n' {
			nextLineStart := pos + 2
			lineIdx++
			added++
			if lineIdx%lineIndexStride == 0 {
				cps = append(cps, nextLineStart)
			}
		}
	}
	return cps, added
}

// WaitIndex blocks until background line indexing completes (useful for tests & exact save/search).
func (d *LargeDoc) WaitIndex() {
	d.mu.RLock()
	done := d.bgDone
	d.mu.RUnlock()
	if done != nil {
		<-done
	}
}

func (d *LargeDoc) Close() error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	d.closed = true
	cancel := d.cancelBg
	done := d.bgDone
	d.cancelBg = nil
	d.bgDone = nil
	oldH := d.mh
	d.mh = nil
	d.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	d.cancelActiveSearches()
	if done != nil {
		<-done
	}
	if oldH != nil {
		err := oldH.Release()
		oldH.WaitClosed()
		return err
	}
	return nil
}

func (d *LargeDoc) Path() string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.path
}

func (d *LargeDoc) SizeBytes() int64 {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.size
}

// SampleHead decodes up to maxBytes from the beginning of the mapped file for content-based language detection.
func (d *LargeDoc) SampleHead(maxBytes int) string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.closed || d.mh == nil {
		return ""
	}
	raw := d.mh.Bytes()
	start := d.bomLen
	if start >= len(raw) {
		return ""
	}
	slice := raw[start:]
	if len(slice) > maxBytes {
		slice = clipEncodedLineBytes(slice, d.sourceEncoding, maxBytes)
	}
	return NormalizeNewlinesToLF(decodeSliceForEncoding(slice, d.sourceEncoding))
}

func (d *LargeDoc) LineCount() int {
	n := int(d.lineCountAtomic.Load())
	if n < 1 {
		return 1
	}
	return n
}

func (d *LargeDoc) IndexingDone() bool {
	return d.indexDoneAtomic.Load()
}

// Encoding returns the active target encoding of the document.
func (d *LargeDoc) Encoding() Encoding {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.targetEncoding
}

// SourceEncoding returns the encoding currently used to interpret the mapped disk bytes.
func (d *LargeDoc) SourceEncoding() Encoding {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.sourceEncoding
}

// TargetEncoding returns the encoding that Save/SaveCopy will write.
func (d *LargeDoc) TargetEncoding() Encoding {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.targetEncoding
}

func (d *LargeDoc) EOL() EOL {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.eol
}

func (d *LargeDoc) SetEOL(eol EOL) {
	d.mu.Lock()
	d.eol = NormalizeEOL(eol)
	d.mu.Unlock()
}

func (d *LargeDoc) Dirty() bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return len(d.edits) > 0 || d.targetEncoding != d.sourceEncoding || d.eol != d.sourceEOL
}

func (d *LargeDoc) EditedLineCount() int {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return len(d.edits)
}

// SetTargetEncoding changes the requested output encoding for Save/SaveCopy without altering
// how existing mapped disk bytes are decoded (sourceEncoding remains intact until saved).
func (d *LargeDoc) SetTargetEncoding(enc Encoding) {
	enc = NormalizeEncoding(enc)
	d.mu.Lock()
	d.targetEncoding = enc
	d.mu.Unlock()
}

// ReloadEncoding re-interprets the existing mapped disk bytes under enc (updating sourceEncoding,
// targetEncoding, bomLen, UTF-16 alignment, and re-indexing whenever boundaries change).
func (d *LargeDoc) ReloadEncoding(enc Encoding) {
	enc = NormalizeEncoding(enc)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return
	}
	prevUTF16 := d.utf16
	prevBE := d.utf16BE
	prevBom := d.bomLen
	d.sourceEncoding = enc
	d.targetEncoding = enc
	d.utf16 = enc == EncodingUTF16LE || enc == EncodingUTF16BE
	d.utf16BE = enc == EncodingUTF16BE
	if d.mh != nil {
		d.bomLen = bomLenFor(d.mh.Bytes(), enc)
	} else {
		d.bomLen = 0
	}
	if d.utf16 != prevUTF16 || (d.utf16 && d.utf16BE != prevBE) || d.bomLen != prevBom {
		d.startIndexingLocked()
	}
}

// SetEncoding re-interprets the mapped bytes under enc (alias of ReloadEncoding for compatibility).
func (d *LargeDoc) SetEncoding(enc Encoding) {
	d.ReloadEncoding(enc)
}

// SetLineEdit records a sparse in-memory edit for a 0-based line index.
func (d *LargeDoc) SetLineEdit(lineIdx int, text string) {
	text = strings.ReplaceAll(NormalizeNewlinesToLF(text), "\n", " ")
	d.mu.Lock()
	if d.edits == nil {
		d.edits = make(map[int]string)
	}
	d.edits[lineIdx] = text
	d.mu.Unlock()
}

// LineText returns the decoded text of 0-based lineIdx in O(1) time (max 63 newline hops).
// Very long single lines are safely clipped on valid UTF-8/UTF-16/GBK character boundaries when displayCap is true.
func (d *LargeDoc) LineText(lineIdx int, displayCap bool) (string, bool) {
	if lineIdx < 0 {
		return "", false
	}
	d.mu.RLock()
	defer d.mu.RUnlock()

	if edited, ok := d.edits[lineIdx]; ok {
		if displayCap && len(edited) > maxLineDisplayBytes {
			return clipUTF8(edited, maxLineDisplayBytes) + " …", true
		}
		return edited, false
	}

	if d.closed || d.mh == nil || lineIdx >= d.indexedLines {
		return "", false
	}
	raw := d.mh.Bytes()
	start, end, ok := lineByteRange(raw, d.checkpoints, d.utf16, d.utf16BE, lineIdx)
	if !ok {
		return "", false
	}

	truncated := false
	slice := raw[start:end]
	if displayCap && len(slice) > maxLineDisplayBytes {
		slice = clipEncodedLineBytes(slice, d.sourceEncoding, maxLineDisplayBytes)
		truncated = true
	}

	decoded := decodeSliceForEncoding(slice, d.sourceEncoding)
	if truncated {
		return decoded + " …", true
	}
	return decoded, false
}

// clipEncodedLineBytes trims slice to <= maxBytes without ever splitting a UTF-8 rune,
// UTF-16 code unit / surrogate pair, or GBK/GB18030 multibyte sequence.
func clipEncodedLineBytes(slice []byte, enc Encoding, maxBytes int) []byte {
	if maxBytes <= 0 {
		return nil
	}
	if len(slice) <= maxBytes {
		return slice
	}
	switch NormalizeEncoding(enc) {
	case EncodingUTF8, EncodingUTF8BOM:
		cut := maxBytes
		// If slice[cut] is a UTF-8 continuation byte (10xxxxxx), walk back to the start byte
		// of the split character so the incomplete character is excluded cleanly.
		for steps := 0; cut > 0 && steps < 4 && !utf8.RuneStart(slice[cut]); steps++ {
			cut--
		}
		return slice[:cut]

	case EncodingUTF16LE, EncodingUTF16BE:
		cut := maxBytes &^ 1 // align to 2-byte UTF-16 code unit boundary
		if cut >= 2 {
			var last uint16
			if enc == EncodingUTF16BE {
				last = uint16(slice[cut-2])<<8 | uint16(slice[cut-1])
			} else {
				last = uint16(slice[cut-1])<<8 | uint16(slice[cut-2])
			}
			// Do not split a UTF-16 surrogate pair (high surrogate 0xD800..0xDBFF).
			if last >= 0xD800 && last <= 0xDBFF {
				cut -= 2
			}
		}
		return slice[:cut]

	case EncodingGBK:
		i := 0
		for i < maxBytes {
			b := slice[i]
			var step int
			if b < 0x80 {
				step = 1
			} else if b >= 0x81 && b <= 0xFE && i+1 < len(slice) {
				if slice[i+1] >= 0x30 && slice[i+1] <= 0x39 {
					step = 4
				} else {
					step = 2
				}
			} else {
				step = 1
			}
			if i+step > maxBytes {
				break
			}
			i += step
		}
		return slice[:i]

	default:
		return slice[:maxBytes]
	}
}

func lineByteRange(raw []byte, checkpoints []int64, utf16, utf16BE bool, lineIdx int) (int64, int64, bool) {
	cpIdx := lineIdx / lineIndexStride
	if cpIdx < 0 || cpIdx >= len(checkpoints) {
		return 0, 0, false
	}
	pos := checkpoints[cpIdx]
	rem := lineIdx % lineIndexStride
	n := int64(len(raw))

	if utf16 {
		for rem > 0 && pos+1 < n {
			next := findUTF16Newline(raw, pos, n, utf16BE)
			if next < 0 {
				return 0, 0, false
			}
			pos = next + 2
			rem--
		}
		end := findUTF16Newline(raw, pos, n, utf16BE)
		if end < 0 {
			end = n
		}
		// Strip trailing UTF-16 '\r'
		if end-pos >= 2 {
			var prev uint16
			if utf16BE {
				prev = uint16(raw[end-2])<<8 | uint16(raw[end-1])
			} else {
				prev = uint16(raw[end-1])<<8 | uint16(raw[end-2])
			}
			if prev == '\r' {
				end -= 2
			}
		}
		return pos, end, true
	}

	for rem > 0 && pos < n {
		idx := bytes.IndexByte(raw[pos:n], '\n')
		if idx < 0 {
			return 0, 0, false
		}
		pos += int64(idx) + 1
		rem--
	}
	end := n
	if idx := bytes.IndexByte(raw[pos:n], '\n'); idx >= 0 {
		end = pos + int64(idx)
	}
	if end > pos && raw[end-1] == '\r' {
		end--
	}
	return pos, end, true
}

func findUTF16Newline(raw []byte, start, end int64, bigEndian bool) int64 {
	for pos := start; pos+1 < end; pos += 2 {
		var code uint16
		if bigEndian {
			code = uint16(raw[pos])<<8 | uint16(raw[pos+1])
		} else {
			code = uint16(raw[pos+1])<<8 | uint16(raw[pos])
		}
		if code == '\n' {
			return pos
		}
	}
	return -1
}

func clipUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	i := maxBytes
	for steps := 0; i > 0 && steps < 4 && !utf8.RuneStart(s[i]); steps++ {
		i--
	}
	return s[:i]
}

// LineByteOffset returns the 0-based byte offset of lineIdx for status bar Pos display.
func (d *LargeDoc) LineByteOffset(lineIdx int) int64 {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.closed || d.mh == nil || lineIdx < 0 || lineIdx >= d.indexedLines {
		return 0
	}
	start, _, ok := lineByteRange(d.mh.Bytes(), d.checkpoints, d.utf16, d.utf16BE, lineIdx)
	if !ok {
		return 0
	}
	return start
}

// Search streams directly over the zero-copy mmap buffer using AVX2 bytes.Index (no string copy).
// Retains the mappedHandle across worker execution so concurrent Close/Save never unmaps in-use memory.
func (d *LargeDoc) Search(ctx context.Context, query string, caseSensitive bool) ([]LargeSearchMatch, bool) {
	if query == "" {
		return nil, false
	}
	d.mu.RLock()
	if d.closed || d.mh == nil || !d.mh.Retain() {
		d.mu.RUnlock()
		return nil, false
	}
	h := d.mh
	raw := h.Bytes()
	enc := d.sourceEncoding
	utf16 := d.utf16
	utf16BE := d.utf16BE
	bomLen := int64(d.bomLen)
	canParallel := !utf16 && d.indexingDone && len(d.checkpoints) >= 4 && int64(len(raw)) >= 8*1024*1024
	var cps []int64
	if canParallel {
		cps = append([]int64(nil), d.checkpoints...)
	}
	d.mu.RUnlock()

	defer func() { _ = h.Release() }()

	searchCtx, cancel := context.WithCancel(ctx)
	searchID := d.registerSearchCancel(cancel)
	defer func() {
		d.unregisterSearchCancel(searchID)
		cancel()
	}()

	if utf16 {
		return d.searchUTF16(searchCtx, raw, bomLen, query, caseSensitive, utf16BE)
	}

	needleBytes, err := encodeSearchNeedle(query, enc)
	if err != nil || len(needleBytes) == 0 {
		return nil, false
	}

	isASCII := isASCIIBytes(needleBytes)

	var lowerNeedle []byte
	if !caseSensitive {
		if isASCII {
			lowerNeedle = bytes.ToLower(needleBytes)
		} else {
			lowerNeedle = []byte(strings.ToLower(query))
		}
	}

	if canParallel {
		return d.searchParallelByte(searchCtx, raw, cps, query, needleBytes, lowerNeedle, enc, caseSensitive, isASCII)
	}

	return d.searchRangeByte(searchCtx, raw, bomLen, int64(len(raw)), 0, query, needleBytes, lowerNeedle, enc, caseSensitive, isASCII, maxLargeSearchMatches)
}

func (d *LargeDoc) searchParallelByte(
	ctx context.Context,
	raw []byte,
	cps []int64,
	query string,
	needleBytes, lowerNeedle []byte,
	enc Encoding,
	caseSensitive, isASCII bool,
) ([]LargeSearchMatch, bool) {
	workers := runtime.GOMAXPROCS(0)
	if workers > 8 {
		workers = 8
	}
	if workers < 2 {
		workers = 2
	}
	if workers > len(cps) {
		workers = len(cps)
	}

	results := make([][]LargeSearchMatch, workers)
	cappedFlags := make([]bool, workers)
	var wg sync.WaitGroup
	n := int64(len(raw))

	for w := 0; w < workers; w++ {
		cpStart := (w * len(cps)) / workers
		cpEnd := ((w + 1) * len(cps)) / workers
		byteStart := cps[cpStart]
		byteEnd := n
		if cpEnd < len(cps) {
			byteEnd = cps[cpEnd]
		}
		startLine := cpStart * lineIndexStride
		w := w
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[w], cappedFlags[w] = d.searchRangeByte(
				ctx, raw, byteStart, byteEnd, startLine,
				query, needleBytes, lowerNeedle, enc, caseSensitive, isASCII, maxLargeSearchMatches,
			)
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return nil, false
	}

	var merged []LargeSearchMatch
	capped := false
	for w := 0; w < workers; w++ {
		if cappedFlags[w] {
			capped = true
		}
		if len(results[w]) == 0 {
			continue
		}
		rem := maxLargeSearchMatches - len(merged)
		if rem <= 0 {
			capped = true
			break
		}
		if len(results[w]) > rem {
			merged = append(merged, results[w][:rem]...)
			capped = true
			break
		}
		merged = append(merged, results[w]...)
	}
	return merged, capped
}

func (d *LargeDoc) searchRangeByte(
	ctx context.Context,
	raw []byte,
	rangeStart, rangeEnd int64,
	startLine int,
	query string,
	needleBytes, lowerNeedle []byte,
	enc Encoding,
	caseSensitive, isASCII bool,
	limit int,
) ([]LargeSearchMatch, bool) {
	var matches []LargeSearchMatch
	capped := false
	lineIdx := startLine
	pos := rangeStart
	const cancelCheckEvery = 4096

	// Fast path: case-sensitive scanning via AVX2 bytes.Index directly over mmap bytes.
	if caseSensitive {
		lineStart := rangeStart
		searchPos := rangeStart
		steps := 0
		for searchPos < rangeEnd {
			steps++
			if steps%cancelCheckEvery == 0 && ctx.Err() != nil {
				return nil, false
			}
			idx := bytes.Index(raw[searchPos:rangeEnd], needleBytes)
			if idx < 0 {
				break
			}
			matchOff := searchPos + int64(idx)
			nlCount := bytes.Count(raw[lineStart:matchOff], []byte{'\n'})
			if nlCount > 0 {
				lineIdx += nlCount
				lastNL := bytes.LastIndexByte(raw[lineStart:matchOff], '\n')
				lineStart = lineStart + int64(lastNL) + 1
			}
			prefix := decodeSliceForEncoding(raw[lineStart:matchOff], enc)
			startRune := utf8.RuneCountInString(prefix)
			endRune := startRune + utf8.RuneCountInString(query)
			matches = append(matches, LargeSearchMatch{
				Line:       lineIdx,
				ByteOffset: matchOff,
				StartRune:  startRune,
				EndRune:    endRune,
			})
			if len(matches) >= limit {
				capped = true
				break
			}
			searchPos = matchOff + int64(len(needleBytes))
		}
		return matches, capped
	}

	// Case-insensitive fast path: scan line-by-line with zero per-line allocation for ASCII.
	for pos < rangeEnd {
		if (lineIdx-startLine)%cancelCheckEvery == 0 && ctx.Err() != nil {
			return nil, false
		}
		end := rangeEnd
		if idx := bytes.IndexByte(raw[pos:rangeEnd], '\n'); idx >= 0 {
			end = pos + int64(idx)
		}
		lineEnd := end
		if lineEnd > pos && raw[lineEnd-1] == '\r' {
			lineEnd--
		}
		lineSlice := raw[pos:lineEnd]
		if len(lineSlice) >= len(lowerNeedle) {
			if isASCII {
				off := 0
				for off <= len(lineSlice)-len(lowerNeedle) {
					hit := indexASCIIFold(lineSlice[off:], lowerNeedle)
					if hit < 0 {
						break
					}
					matchLocal := off + hit
					prefix := decodeSliceForEncoding(lineSlice[:matchLocal], enc)
					startRune := utf8.RuneCountInString(prefix)
					endRune := startRune + utf8.RuneCountInString(query)
					matches = append(matches, LargeSearchMatch{
						Line:       lineIdx,
						ByteOffset: pos + int64(matchLocal),
						StartRune:  startRune,
						EndRune:    endRune,
					})
					if len(matches) >= limit {
						return matches, true
					}
					off = matchLocal + len(lowerNeedle)
				}
			} else {
				decoded := decodeSliceForEncoding(lineSlice, enc)
				for _, fm := range findLineMatchesCaseFold(decoded, query) {
					matches = append(matches, LargeSearchMatch{
						Line:       lineIdx,
						ByteOffset: pos,
						StartRune:  fm[0],
						EndRune:    fm[1],
					})
					if len(matches) >= limit {
						return matches, true
					}
				}
			}
		}
		if end >= rangeEnd {
			break
		}
		pos = end + 1
		lineIdx++
	}
	return matches, capped
}

func (d *LargeDoc) searchUTF16(ctx context.Context, raw []byte, bomLen int64, query string, caseSensitive bool, bigEndian bool) ([]LargeSearchMatch, bool) {
	var matches []LargeSearchMatch
	lineIdx := 0
	pos := bomLen
	n := int64(len(raw))
	enc := EncodingUTF16LE
	if bigEndian {
		enc = EncodingUTF16BE
	}
	for pos+1 < n {
		if lineIdx%2048 == 0 && ctx.Err() != nil {
			return nil, false
		}
		end := findUTF16Newline(raw, pos, n, bigEndian)
		if end < 0 {
			end = n
		}
		decoded := decodeSliceForEncoding(raw[pos:end], enc)
		decoded = strings.TrimSuffix(decoded, "\r")
		if caseSensitive {
			for _, fm := range findLineMatchesExact(decoded, query) {
				matches = append(matches, LargeSearchMatch{Line: lineIdx, ByteOffset: pos, StartRune: fm[0], EndRune: fm[1]})
				if len(matches) >= maxLargeSearchMatches {
					return matches, true
				}
			}
		} else {
			for _, fm := range findLineMatchesCaseFold(decoded, query) {
				matches = append(matches, LargeSearchMatch{Line: lineIdx, ByteOffset: pos, StartRune: fm[0], EndRune: fm[1]})
				if len(matches) >= maxLargeSearchMatches {
					return matches, true
				}
			}
		}
		if end >= n {
			break
		}
		pos = end + 2
		lineIdx++
	}
	return matches, false
}

func decodeSliceForEncoding(slice []byte, enc Encoding) string {
	if len(slice) == 0 {
		return ""
	}
	switch NormalizeEncoding(enc) {
	case EncodingUTF8, EncodingUTF8BOM:
		return string(slice)
	case EncodingLatin1:
		return decodeLatin1(slice)
	default:
		if decoded, err := DecodeWithEncoding(slice, enc); err == nil {
			return decoded
		}
		return string(slice)
	}
}

func encodeSearchNeedle(query string, enc Encoding) ([]byte, error) {
	switch NormalizeEncoding(enc) {
	case EncodingUTF8, EncodingUTF8BOM:
		return []byte(query), nil
	default:
		return Encode(query, enc, EOLLF)
	}
}

func isASCIIBytes(b []byte) bool {
	for _, c := range b {
		if c >= 0x80 {
			return false
		}
	}
	return true
}

// indexASCIIFold finds lowerNeedle (already ASCII-lowercased) inside haystack with zero allocations.
func indexASCIIFold(haystack, lowerNeedle []byte) int {
	nLen := len(lowerNeedle)
	if nLen == 0 || len(haystack) < nLen {
		return -1
	}
	firstLower := lowerNeedle[0]
	firstUpper := firstLower
	if firstLower >= 'a' && firstLower <= 'z' {
		firstUpper = firstLower - 32
	}
	limit := len(haystack) - nLen
	for i := 0; i <= limit; i++ {
		c := haystack[i]
		if c != firstLower && c != firstUpper {
			continue
		}
		matched := true
		for j := 1; j < nLen; j++ {
			hc := haystack[i+j]
			if hc >= 'A' && hc <= 'Z' {
				hc += 32
			}
			if hc != lowerNeedle[j] {
				matched = false
				break
			}
		}
		if matched {
			return i
		}
	}
	return -1
}

func findLineMatchesExact(line, query string) [][2]int {
	var out [][2]int
	qRunes := utf8.RuneCountInString(query)
	searchFrom := 0
	lastByte := 0
	runeOff := 0
	for searchFrom < len(line) {
		idx := strings.Index(line[searchFrom:], query)
		if idx < 0 {
			break
		}
		matchByte := searchFrom + idx
		runeOff += utf8.RuneCountInString(line[lastByte:matchByte])
		lastByte = matchByte
		out = append(out, [2]int{runeOff, runeOff + qRunes})
		searchFrom = matchByte + len(query)
	}
	return out
}

func findLineMatchesCaseFold(line, query string) [][2]int {
	lowerLine := strings.ToLower(line)
	lowerQuery := strings.ToLower(query)
	if lowerQuery == "" {
		return nil
	}
	return findLineMatchesExact(lowerLine, lowerQuery)
}

func needsLineTranscode(srcEnc, dstEnc Encoding) bool {
	srcEnc = NormalizeEncoding(srcEnc)
	dstEnc = NormalizeEncoding(dstEnc)
	if srcEnc == dstEnc {
		return false
	}
	isUTF8Pair := (srcEnc == EncodingUTF8 || srcEnc == EncodingUTF8BOM) &&
		(dstEnc == EncodingUTF8 || dstEnc == EncodingUTF8BOM)
	return !isUTF8Pair
}

func encodedEOLBytes(enc Encoding, eol EOL) []byte {
	eol = NormalizeEOL(eol)
	switch NormalizeEncoding(enc) {
	case EncodingUTF16LE:
		switch eol {
		case EOLLF:
			return []byte{'\n', 0}
		case EOLCR:
			return []byte{'\r', 0}
		default:
			return []byte{'\r', 0, '\n', 0}
		}
	case EncodingUTF16BE:
		switch eol {
		case EOLLF:
			return []byte{0, '\n'}
		case EOLCR:
			return []byte{0, '\r'}
		default:
			return []byte{0, '\r', 0, '\n'}
		}
	default:
		switch eol {
		case EOLLF:
			return []byte{'\n'}
		case EOLCR:
			return []byte{'\r'}
		default:
			return []byte{'\r', '\n'}
		}
	}
}

type largeSaveSnapshot struct {
	sourcePath string
	targetEnc  Encoding
	targetEOL  EOL
	edits      map[int]string
}

// streamToTempFile streams the document (with sparse edits overlay and encoding/EOL conversion)
// into a temporary file in dir WITHOUT holding d.mu across disk I/O.
func (d *LargeDoc) streamToTempFile(dir string) (string, largeSaveSnapshot, error) {
	d.WaitIndex()

	d.mu.RLock()
	if d.closed || d.mh == nil || !d.mh.Retain() {
		d.mu.RUnlock()
		return "", largeSaveSnapshot{}, errors.New("大文件句柄已关闭")
	}
	h := d.mh
	raw := h.Bytes()
	sourcePath := d.path
	totalLines := d.indexedLines
	srcEnc := d.sourceEncoding
	dstEnc := d.targetEncoding
	dstEOL := d.eol
	utf16 := d.utf16
	utf16BE := d.utf16BE
	cps := append([]int64(nil), d.checkpoints...)
	edits := make(map[int]string, len(d.edits))
	for k, v := range d.edits {
		edits[k] = v
	}
	d.mu.RUnlock()

	defer func() { _ = h.Release() }()

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", largeSaveSnapshot{}, err
	}
	tmp, err := os.CreateTemp(dir, ".fancun-notepad-*.tmp")
	if err != nil {
		return "", largeSaveSnapshot{}, err
	}
	tmpPath := tmp.Name()
	bw := bufio.NewWriterSize(tmp, 256*1024)

	transcode := needsLineTranscode(srcEnc, dstEnc)
	eolBytes := encodedEOLBytes(dstEnc, dstEOL)

	writeErr := func() error {
		switch dstEnc {
		case EncodingUTF8BOM:
			if _, err := bw.Write([]byte{0xEF, 0xBB, 0xBF}); err != nil {
				return err
			}
		case EncodingUTF16LE:
			if _, err := bw.Write([]byte{0xFF, 0xFE}); err != nil {
				return err
			}
		case EncodingUTF16BE:
			if _, err := bw.Write([]byte{0xFE, 0xFF}); err != nil {
				return err
			}
		}

		for lineIdx := 0; lineIdx < totalLines; lineIdx++ {
			if edited, ok := edits[lineIdx]; ok {
				encBytes, err := encodeLineNoBOM(edited, dstEnc)
				if err != nil {
					return err
				}
				if _, err := bw.Write(encBytes); err != nil {
					return err
				}
			} else {
				start, end, ok := lineByteRange(raw, cps, utf16, utf16BE, lineIdx)
				if ok && end > start {
					if transcode {
						decoded := decodeSliceForEncoding(raw[start:end], srcEnc)
						encBytes, err := encodeLineNoBOM(decoded, dstEnc)
						if err != nil {
							return err
						}
						if _, err := bw.Write(encBytes); err != nil {
							return err
						}
					} else {
						if _, err := bw.Write(raw[start:end]); err != nil {
							return err
						}
					}
				}
			}
			if lineIdx < totalLines-1 {
				if _, err := bw.Write(eolBytes); err != nil {
					return err
				}
			}
		}
		return bw.Flush()
	}()
	closeErr := tmp.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(tmpPath)
		if writeErr != nil {
			return "", largeSaveSnapshot{}, writeErr
		}
		return "", largeSaveSnapshot{}, closeErr
	}

	return tmpPath, largeSaveSnapshot{
		sourcePath: sourcePath,
		targetEnc:  dstEnc,
		targetEOL:  dstEOL,
		edits:      edits,
	}, nil
}

// Save streams the file (applying sparse line edits and encoding/EOL transcoding) to a temp file
// without holding the write lock across disk I/O, cleanly releases active mmaps before atomic replace,
// and remaps with updated sourceEncoding and bomLen.
func (d *LargeDoc) Save(targetPath string) error {
	d.saveMu.Lock()
	defer d.saveMu.Unlock()

	if strings.TrimSpace(targetPath) == "" {
		targetPath = d.Path()
	}
	dir := filepath.Dir(targetPath)
	tmpPath, snap, err := d.streamToTempFile(dir)
	if err != nil {
		return err
	}

	// Preserve original file permissions when overwriting on Unix.
	if info, statErr := os.Stat(targetPath); statErr == nil && !info.IsDir() {
		_ = os.Chmod(tmpPath, info.Mode().Perm())
	} else {
		_ = os.Chmod(tmpPath, 0o644)
	}

	// Briefly acquire write lock to detach current mmap and cancel background workers/searches,
	// then wait for all active mmap readers to release BEFORE calling replaceFile (required on Windows).
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		_ = os.Remove(tmpPath)
		return errors.New("大文件句柄已关闭")
	}
	d.stopBackgroundIndexLocked()
	if d.closed {
		d.mu.Unlock()
		_ = os.Remove(tmpPath)
		return errors.New("大文件句柄已关闭")
	}
	oldH := d.mh
	d.mh = nil
	origPath := d.path
	d.mu.Unlock()

	d.cancelActiveSearches()
	if oldH != nil {
		_ = oldH.Release()
		oldH.WaitClosed()
	}

	if err := replaceFile(tmpPath, targetPath); err != nil {
		_ = os.Remove(tmpPath)
		// Best-effort remap original file so user never loses access or edits.
		if remapped, rerr := openMappedFile(origPath); rerr == nil {
			d.mu.Lock()
			if !d.closed {
				d.mh = newMappedHandle(remapped)
			} else {
				_ = remapped.Close()
			}
			d.mu.Unlock()
		}
		return fmt.Errorf("替换文件失败: %w", err)
	}

	newMF, err := openMappedFile(targetPath)
	if err != nil {
		return err
	}
	newH := newMappedHandle(newMF)
	newRaw := newMF.Bytes()

	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		_ = newH.Release()
		return errors.New("大文件句柄已关闭")
	}
	d.path = targetPath
	d.mh = newH
	d.size = int64(len(newRaw))
	d.sourceEncoding = snap.targetEnc
	d.sourceEOL = snap.targetEOL
	d.utf16 = snap.targetEnc == EncodingUTF16LE || snap.targetEnc == EncodingUTF16BE
	d.utf16BE = snap.targetEnc == EncodingUTF16BE
	d.bomLen = bomLenFor(newRaw, snap.targetEnc)
	// Remove only the edits that were flushed in this snapshot (preserves any concurrent edits).
	for k, savedVal := range snap.edits {
		if curVal, ok := d.edits[k]; ok && curVal == savedVal {
			delete(d.edits, k)
		}
	}
	d.startIndexingLocked()
	d.mu.Unlock()
	return nil
}

// SaveCopy streams a copy of the large file (including unsaved edits and pending encoding/EOL conversion)
// to targetPath without altering this LargeDoc's backing path, mmap handle, or dirty state.
func (d *LargeDoc) SaveCopy(targetPath string) error {
	if strings.TrimSpace(targetPath) == "" {
		return errors.New("保存路径为空")
	}
	d.saveMu.Lock()
	defer d.saveMu.Unlock()

	if samePath(targetPath, d.Path()) {
		return errors.New("副本路径不能与当前打开的大文件相同")
	}
	dir := filepath.Dir(targetPath)
	tmpPath, _, err := d.streamToTempFile(dir)
	if err != nil {
		return err
	}
	_ = os.Chmod(tmpPath, 0o644)
	if err := replaceFile(tmpPath, targetPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("保存副本失败: %w", err)
	}
	return nil
}

// Rename renames the backing file on disk (cleanly releasing the mmap handle first so Windows allows it)
// and remaps at newPath while preserving all unsaved line edits, target encoding, and EOL settings.
func (d *LargeDoc) Rename(newPath string) error {
	if strings.TrimSpace(newPath) == "" {
		return errors.New("目标路径为空")
	}
	d.saveMu.Lock()
	defer d.saveMu.Unlock()

	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return errors.New("大文件句柄已关闭")
	}
	oldPath := d.path
	if samePath(oldPath, newPath) {
		d.mu.Unlock()
		return nil
	}
	wasDone := d.indexingDone
	d.stopBackgroundIndexLocked()
	if d.closed {
		d.mu.Unlock()
		return errors.New("大文件句柄已关闭")
	}
	oldH := d.mh
	d.mh = nil
	d.mu.Unlock()

	d.cancelActiveSearches()
	if oldH != nil {
		_ = oldH.Release()
		oldH.WaitClosed()
	}

	if err := os.Rename(oldPath, newPath); err != nil {
		// Restore original mapping cleanly on failure; all edits remain intact.
		if remapped, rerr := openMappedFile(oldPath); rerr == nil {
			d.mu.Lock()
			if !d.closed {
				d.mh = newMappedHandle(remapped)
				if !wasDone {
					d.startIndexingLocked()
				}
			} else {
				_ = remapped.Close()
			}
			d.mu.Unlock()
		}
		return err
	}

	newMF, err := openMappedFile(newPath)
	if err != nil {
		return err
	}
	newH := newMappedHandle(newMF)

	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		_ = newH.Release()
		return errors.New("大文件句柄已关闭")
	}
	d.path = newPath
	d.mh = newH
	if !wasDone {
		d.startIndexingLocked()
	}
	d.mu.Unlock()
	return nil
}

func encodeLineNoBOM(line string, enc Encoding) ([]byte, error) {
	if line == "" {
		return nil, nil
	}
	raw, err := Encode(line, enc, EOLLF)
	if err != nil {
		return nil, err
	}
	switch NormalizeEncoding(enc) {
	case EncodingUTF8BOM:
		return bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}), nil
	case EncodingUTF16LE:
		return bytes.TrimPrefix(raw, []byte{0xFF, 0xFE}), nil
	case EncodingUTF16BE:
		return bytes.TrimPrefix(raw, []byte{0xFE, 0xFF}), nil
	default:
		return raw, nil
	}
}

// writeFileAtomic writes data to a temp file in targetPath's directory and atomically replaces targetPath,
// ensuring an I/O or permission error never deletes or truncates the existing file.
func writeFileAtomic(targetPath string, data []byte) error {
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	perm := fs.FileMode(0o644)
	if info, err := os.Stat(targetPath); err == nil && !info.IsDir() {
		perm = info.Mode().Perm()
	}

	tmp, err := os.CreateTemp(dir, ".fancun-notepad-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	_ = os.Chmod(tmpPath, perm)
	if err := replaceFile(tmpPath, targetPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

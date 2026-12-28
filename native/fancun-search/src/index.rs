use std::collections::{HashMap, HashSet};
use std::ops::Range;
use std::thread;

use crate::mmap::MmapView;
use crate::pinyin::{has_cjk, to_pinyin_initials};

/// Overflow sentinel for a trigram whose posting list exceeds the density threshold.
pub const TRIGRAM_OVERFLOW: u32 = u32::MAX;

/// Compact 16-byte entry referencing deduplicated parent directory and filename arenas.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
#[repr(C)]
pub struct Entry {
    pub dir_id: u32,
    pub name_off: u32,
    pub lower_off: u32,
    pub name_len: u16,
    /// Bits 0..13: lower_len (up to 16383 bytes, includes optional `\0<pinyin>` suffix for CJK names)
    /// Bit 14: is_dir, Bit 15: lower_same
    pub meta: u16,
}

impl Entry {
    #[inline]
    pub fn new(
        dir_id: u32,
        name_off: u32,
        name_len: u16,
        lower_off: u32,
        lower_len: u16,
        is_dir: bool,
        lower_same: bool,
    ) -> Self {
        let clamped_lower = lower_len.min(0x3FFF);
        let mut meta = clamped_lower;
        if is_dir {
            meta |= 1 << 14;
        }
        if lower_same {
            meta |= 1 << 15;
        }
        Self {
            dir_id,
            name_off,
            lower_off,
            name_len,
            meta,
        }
    }

    #[inline]
    pub fn is_dir(self) -> bool {
        (self.meta & (1 << 14)) != 0
    }

    #[inline]
    pub fn lower_same(self) -> bool {
        (self.meta & (1 << 15)) != 0
    }

    #[inline]
    pub fn lower_len(self) -> usize {
        (self.meta & 0x3FFF) as usize
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
#[repr(C)]
pub struct DirEntry {
    pub off: u32,
    pub len: u16,
    pub _pad: u16,
}

#[derive(Clone, Debug, PartialEq)]
pub struct SearchHit {
    pub name: String,
    pub path: String,
    pub is_dir: bool,
    pub score: f64,
}

/// Owned in-memory arena backing (used during build and TSV import).
pub struct OwnedArena {
    pub dirs: Vec<DirEntry>,
    pub dir_buf: Vec<u8>,
    pub names_buf: Vec<u8>,
    pub entries: Vec<Entry>,
    pub tri_keys: Vec<u32>,
    pub tri_starts: Vec<u32>,
    pub tri_lens: Vec<u32>,
    pub tri_postings: Vec<u32>,
}

/// Zero-copy read-only memory-mapped arena backing (`FCIDX002`).
pub struct MappedArena {
    view: MmapView,
    dirs_range: Range<usize>,
    dir_buf_range: Range<usize>,
    names_buf_range: Range<usize>,
    entries_range: Range<usize>,
    tri_keys_range: Range<usize>,
    tri_starts_range: Range<usize>,
    tri_lens_range: Range<usize>,
    tri_postings_range: Range<usize>,
}

impl MappedArena {
    #[allow(clippy::too_many_arguments)]
    pub fn new(
        view: MmapView,
        dirs_range: Range<usize>,
        dir_buf_range: Range<usize>,
        names_buf_range: Range<usize>,
        entries_range: Range<usize>,
        tri_keys_range: Range<usize>,
        tri_starts_range: Range<usize>,
        tri_lens_range: Range<usize>,
        tri_postings_range: Range<usize>,
    ) -> Result<Self, std::io::Error> {
        let len = view.as_bytes().len();
        let check = |r: &Range<usize>, elem_size: usize, align: usize| -> Result<(), std::io::Error> {
            if r.start > r.end || r.end > len || (r.end - r.start) % elem_size != 0 {
                return Err(std::io::Error::new(
                    std::io::ErrorKind::InvalidData,
                    "corrupted fcidx section bounds",
                ));
            }
            let ptr = unsafe { view.as_bytes().as_ptr().add(r.start) } as usize;
            if align > 1 && ptr % align != 0 {
                return Err(std::io::Error::new(
                    std::io::ErrorKind::InvalidData,
                    "unaligned fcidx section",
                ));
            }
            Ok(())
        };
        check(&dirs_range, std::mem::size_of::<DirEntry>(), std::mem::align_of::<DirEntry>())?;
        check(&dir_buf_range, 1, 1)?;
        check(&names_buf_range, 1, 1)?;
        check(&entries_range, std::mem::size_of::<Entry>(), std::mem::align_of::<Entry>())?;
        check(&tri_keys_range, 4, 4)?;
        check(&tri_starts_range, 4, 4)?;
        check(&tri_lens_range, 4, 4)?;
        check(&tri_postings_range, 4, 4)?;
        Ok(Self {
            view,
            dirs_range,
            dir_buf_range,
            names_buf_range,
            entries_range,
            tri_keys_range,
            tri_starts_range,
            tri_lens_range,
            tri_postings_range,
        })
    }

    #[inline]
    fn cast_slice<T>(&self, range: &Range<usize>) -> &[T] {
        let bytes = &self.view.as_bytes()[range.clone()];
        let count = bytes.len() / std::mem::size_of::<T>();
        if count == 0 {
            return &[];
        }
        unsafe { std::slice::from_raw_parts(bytes.as_ptr() as *const T, count) }
    }

    #[inline]
    pub fn dirs(&self) -> &[DirEntry] {
        self.cast_slice(&self.dirs_range)
    }

    #[inline]
    pub fn dir_buf(&self) -> &[u8] {
        &self.view.as_bytes()[self.dir_buf_range.clone()]
    }

    #[inline]
    pub fn names_buf(&self) -> &[u8] {
        &self.view.as_bytes()[self.names_buf_range.clone()]
    }

    #[inline]
    pub fn entries(&self) -> &[Entry] {
        self.cast_slice(&self.entries_range)
    }

    #[inline]
    pub fn tri_keys(&self) -> &[u32] {
        self.cast_slice(&self.tri_keys_range)
    }

    #[inline]
    pub fn tri_starts(&self) -> &[u32] {
        self.cast_slice(&self.tri_starts_range)
    }

    #[inline]
    pub fn tri_lens(&self) -> &[u32] {
        self.cast_slice(&self.tri_lens_range)
    }

    #[inline]
    pub fn tri_postings(&self) -> &[u32] {
        self.cast_slice(&self.tri_postings_range)
    }
}

pub enum ArenaStore {
    Owned(OwnedArena),
    Mapped(MappedArena),
}

/// Incremental entry appended via `.delta` or `fancun_engine_append` on top of an immutable base snapshot.
pub struct TailEntry {
    pub path: String,
    pub lower_path: String,
    pub name: String,
    pub lower_name: String,
    pub pinyin: String,
    pub is_dir: bool,
}

/// Hybrid index: zero-copy `mmap` (or owned) base arena + live incremental tail + tombstone deletions.
pub struct ArenaIndex {
    pub volumes: Vec<String>,
    pub store: ArenaStore,
    pub tail: Vec<TailEntry>,
    tail_seen: HashSet<String>,
    /// Lowercased full paths removed/renamed away since snapshot build.
    deleted_paths: HashSet<String>,
}

impl ArenaIndex {
    pub fn empty() -> Self {
        Self {
            volumes: Vec::new(),
            store: ArenaStore::Owned(OwnedArena {
                dirs: Vec::new(),
                dir_buf: Vec::new(),
                names_buf: Vec::new(),
                entries: Vec::new(),
                tri_keys: Vec::new(),
                tri_starts: Vec::new(),
                tri_lens: Vec::new(),
                tri_postings: Vec::new(),
            }),
            tail: Vec::new(),
            tail_seen: HashSet::new(),
            deleted_paths: HashSet::new(),
        }
    }

    pub fn from_mapped(volumes: Vec<String>, mapped: MappedArena) -> Self {
        Self {
            volumes,
            store: ArenaStore::Mapped(mapped),
            tail: Vec::new(),
            tail_seen: HashSet::new(),
            deleted_paths: HashSet::new(),
        }
    }

    #[allow(clippy::too_many_arguments)]
    pub fn from_owned_parts(
        volumes: Vec<String>,
        dirs: Vec<DirEntry>,
        dir_buf: Vec<u8>,
        names_buf: Vec<u8>,
        entries: Vec<Entry>,
        tri_keys: Vec<u32>,
        tri_starts: Vec<u32>,
        tri_lens: Vec<u32>,
        tri_postings: Vec<u32>,
    ) -> Self {
        Self {
            volumes,
            store: ArenaStore::Owned(OwnedArena {
                dirs,
                dir_buf,
                names_buf,
                entries,
                tri_keys,
                tri_starts,
                tri_lens,
                tri_postings,
            }),
            tail: Vec::new(),
            tail_seen: HashSet::new(),
            deleted_paths: HashSet::new(),
        }
    }

    #[inline]
    pub fn dirs(&self) -> &[DirEntry] {
        match &self.store {
            ArenaStore::Owned(o) => &o.dirs,
            ArenaStore::Mapped(m) => m.dirs(),
        }
    }

    #[inline]
    pub fn dir_buf(&self) -> &[u8] {
        match &self.store {
            ArenaStore::Owned(o) => &o.dir_buf,
            ArenaStore::Mapped(m) => m.dir_buf(),
        }
    }

    #[inline]
    pub fn names_buf(&self) -> &[u8] {
        match &self.store {
            ArenaStore::Owned(o) => &o.names_buf,
            ArenaStore::Mapped(m) => m.names_buf(),
        }
    }

    #[inline]
    pub fn entries(&self) -> &[Entry] {
        match &self.store {
            ArenaStore::Owned(o) => &o.entries,
            ArenaStore::Mapped(m) => m.entries(),
        }
    }

    #[inline]
    pub fn tri_keys(&self) -> &[u32] {
        match &self.store {
            ArenaStore::Owned(o) => &o.tri_keys,
            ArenaStore::Mapped(m) => m.tri_keys(),
        }
    }

    #[inline]
    pub fn tri_starts(&self) -> &[u32] {
        match &self.store {
            ArenaStore::Owned(o) => &o.tri_starts,
            ArenaStore::Mapped(m) => m.tri_starts(),
        }
    }

    #[inline]
    pub fn tri_lens(&self) -> &[u32] {
        match &self.store {
            ArenaStore::Owned(o) => &o.tri_lens,
            ArenaStore::Mapped(m) => m.tri_lens(),
        }
    }

    #[inline]
    pub fn tri_postings(&self) -> &[u32] {
        match &self.store {
            ArenaStore::Owned(o) => &o.tri_postings,
            ArenaStore::Mapped(m) => m.tri_postings(),
        }
    }

    #[inline]
    pub fn is_mapped(&self) -> bool {
        matches!(self.store, ArenaStore::Mapped(_))
    }

    #[inline]
    pub fn count(&self) -> usize {
        self.entries()
            .len()
            .saturating_add(self.tail.len())
            .saturating_sub(self.deleted_paths.len())
    }

    /// Returns heap bytes owned directly by the process (mapped view resides in shared OS file cache).
    pub fn private_memory_bytes(&self) -> usize {
        let tail_bytes = self.tail.len() * 192 + self.deleted_paths.len() * 64;
        match &self.store {
            ArenaStore::Mapped(_) => tail_bytes,
            ArenaStore::Owned(o) => {
                o.dirs.len() * std::mem::size_of::<DirEntry>()
                    + o.dir_buf.len()
                    + o.names_buf.len()
                    + o.entries.len() * std::mem::size_of::<Entry>()
                    + o.tri_keys.len() * 4
                    + o.tri_starts.len() * 4
                    + o.tri_lens.len() * 4
                    + o.tri_postings.len() * 4
                    + tail_bytes
            }
        }
    }

    #[inline]
    pub fn dir_bytes(&self, dir_id: u32) -> &[u8] {
        let dirs = self.dirs();
        let buf = self.dir_buf();
        if let Some(d) = dirs.get(dir_id as usize) {
            let start = d.off as usize;
            let end = start.saturating_add(d.len as usize);
            if end <= buf.len() {
                return &buf[start..end];
            }
        }
        b""
    }

    #[inline]
    pub fn entry_name_bytes(&self, e: Entry) -> &[u8] {
        let buf = self.names_buf();
        let start = e.name_off as usize;
        let end = start.saturating_add(e.name_len as usize);
        if end <= buf.len() {
            &buf[start..end]
        } else {
            b""
        }
    }

    /// Returns raw lower blob: either `lower_name` (ASCII) or `lower_name\0pinyin_initials` (CJK).
    #[inline]
    pub fn entry_lower_blob(&self, e: Entry) -> &[u8] {
        let buf = self.names_buf();
        let start = e.lower_off as usize;
        let end = start.saturating_add(e.lower_len());
        if end <= buf.len() {
            &buf[start..end]
        } else {
            b""
        }
    }

    /// Splits raw lower blob into `(lower_name, optional_pinyin_initials)`.
    #[inline]
    pub fn entry_lower_and_pinyin(&self, e: Entry) -> (&[u8], &[u8]) {
        let blob = self.entry_lower_blob(e);
        if let Some(sep) = blob.iter().position(|&b| b == 0) {
            (&blob[..sep], &blob[sep + 1..])
        } else {
            (blob, b"")
        }
    }

    pub fn resolve_path(&self, e: Entry) -> String {
        let dir = self.dir_bytes(e.dir_id);
        let name = self.entry_name_bytes(e);
        if dir.is_empty() {
            return String::from_utf8_lossy(name).into_owned();
        }
        let needs_sep = !matches!(dir.last(), Some(b'\\') | Some(b'/'));
        let mut out = Vec::with_capacity(dir.len() + name.len() + usize::from(needs_sep));
        out.extend_from_slice(dir);
        if needs_sep {
            out.push(b'\\');
        }
        out.extend_from_slice(name);
        String::from_utf8_lossy(&out).into_owned()
    }

    /// Appends incremental `+` entries onto the live tail (works even when base is `mmap` read-only!).
    pub fn append_entries(&mut self, items: &[(bool, &str)]) -> usize {
        let mut added = 0usize;
        for &(is_dir, raw_path) in items {
            let path = raw_path.trim();
            if path.is_empty() {
                continue;
            }
            let lower_path = path.to_lowercase();
            // Recreated path resurrects any prior tombstone.
            self.deleted_paths.remove(&lower_path);
            if !self.tail_seen.insert(lower_path.clone()) {
                continue;
            }
            let (_, name) = split_dir_name(path);
            if name.is_empty() {
                continue;
            }
            let lower_name = name.to_lowercase();
            let mut py_buf = Vec::new();
            if has_cjk(name) {
                to_pinyin_initials(name, &mut py_buf);
            }
            let pinyin = String::from_utf8(py_buf).unwrap_or_default();
            if let Some(vol) = extract_volume_root(path) {
                if !self.volumes.iter().any(|v| v.eq_ignore_ascii_case(&vol)) {
                    self.volumes.push(vol);
                    self.volumes.sort();
                }
            }
            self.tail.push(TailEntry {
                path: path.to_string(),
                lower_path,
                name: name.to_string(),
                lower_name,
                pinyin,
                is_dir,
            });
            added += 1;
        }
        added
    }

    /// Marks paths as deleted (tombstoned) so removed/renamed-away files vanish immediately.
    pub fn remove_paths(&mut self, paths: &[&str]) -> usize {
        let mut removed = 0usize;
        for &raw in paths {
            let trimmed = raw.trim();
            if trimmed.is_empty() {
                continue;
            }
            let key = trimmed.to_lowercase();
            if self.deleted_paths.insert(key) {
                removed += 1;
            }
        }
        removed
    }

    /// Searches the index (base + tail, filtering tombstones) and returns up to `limit` ranked hits.
    pub fn search(&self, raw_query: &str, limit: usize) -> Vec<SearchHit> {
        let query = raw_query.trim();
        if query.chars().count() < 2 || (self.entries().is_empty() && self.tail.is_empty()) {
            return Vec::new();
        }
        let limit = if limit == 0 { 24 } else { limit };
        let normalized = query.to_lowercase();
        let tokens: Vec<&str> = normalized.split_whitespace().filter(|t| !t.is_empty()).collect();
        if tokens.is_empty() {
            return Vec::new();
        }

        let max_candidates = limit.saturating_mul(8).max(64);
        let base_scored = if self.entries().is_empty() {
            Vec::new()
        } else if tokens.len() >= 2 {
            self.search_multi_token(&tokens, max_candidates)
        } else {
            let path_like = is_path_like(query);
            let match_query = if path_like {
                let base = path_basename(&normalized);
                if !base.is_empty() && base != "." {
                    base.to_string()
                } else {
                    normalized.clone()
                }
            } else {
                normalized.clone()
            };
            let mq_bytes = match_query.as_bytes();
            let norm_bytes = normalized.as_bytes();

            if path_like {
                self.search_path_like(mq_bytes, norm_bytes, max_candidates)
            } else if mq_bytes.len() >= 3 && !self.tri_keys().is_empty() {
                match self.try_trigram_search(mq_bytes, norm_bytes, max_candidates) {
                    Some(res) => res,
                    None => self.search_parallel_scan(mq_bytes, norm_bytes, max_candidates),
                }
            } else {
                self.search_parallel_scan(mq_bytes, norm_bytes, max_candidates)
            }
        };

        let mut combined: Vec<SearchHit> = Vec::with_capacity(limit.min(base_scored.len() + self.tail.len()));
        let mut seen = HashSet::with_capacity(limit * 2);

        // Sort base candidates first
        let mut base_scored = base_scored;
        base_scored.sort_by(|a, b| {
            b.score
                .partial_cmp(&a.score)
                .unwrap_or(std::cmp::Ordering::Equal)
                .then_with(|| {
                    let (na, _) = self.entry_lower_and_pinyin(self.entries()[a.idx as usize]);
                    let (nb, _) = self.entry_lower_and_pinyin(self.entries()[b.idx as usize]);
                    na.cmp(nb)
                })
        });

        let entries = self.entries();
        for cand in base_scored {
            let e = entries[cand.idx as usize];
            let path = self.resolve_path(e);
            if path.is_empty() {
                continue;
            }
            let key = path.to_lowercase();
            if self.deleted_paths.contains(&key) || !seen.insert(key) {
                continue;
            }
            let name = String::from_utf8_lossy(self.entry_name_bytes(e)).into_owned();
            combined.push(SearchHit {
                name,
                path,
                is_dir: e.is_dir(),
                score: cand.score,
            });
            if combined.len() >= limit * 2 {
                break;
            }
        }

        // Also scan incremental tail entries (usually 0..few hundred entries -> microseconds)
        if !self.tail.is_empty() {
            let path_like = is_path_like(query);
            for t in &self.tail {
                if self.deleted_paths.contains(&t.lower_path) {
                    continue;
                }
                if let Some(score) = score_tail_entry(t, &normalized, &tokens, path_like) {
                    if seen.insert(t.lower_path.clone()) {
                        combined.push(SearchHit {
                            name: t.name.clone(),
                            path: t.path.clone(),
                            is_dir: t.is_dir,
                            score,
                        });
                    }
                }
            }
        }

        combined.sort_by(|a, b| {
            b.score
                .partial_cmp(&a.score)
                .unwrap_or(std::cmp::Ordering::Equal)
                .then_with(|| a.name.to_lowercase().cmp(&b.name.to_lowercase()))
        });
        if combined.len() > limit {
            combined.truncate(limit);
        }
        combined
    }

    fn lookup_trigram(&self, tri: u32) -> TrigramLookup<'_> {
        let keys = self.tri_keys();
        match keys.binary_search(&tri) {
            Ok(pos) => {
                let start = self.tri_starts()[pos];
                if start == TRIGRAM_OVERFLOW {
                    TrigramLookup::Overflow
                } else {
                    let s = start as usize;
                    let l = self.tri_lens()[pos] as usize;
                    TrigramLookup::Postings(&self.tri_postings()[s..s + l])
                }
            }
            Err(_) => TrigramLookup::Missing,
        }
    }

    fn try_trigram_search(
        &self,
        mq: &[u8],
        norm: &[u8],
        max_candidates: usize,
    ) -> Option<Vec<ScoredIdx>> {
        let mut tris = Vec::with_capacity(mq.len());
        extract_unique_trigrams(mq, &mut tris);
        if tris.is_empty() {
            return None;
        }

        let mut lists: Vec<&[u32]> = Vec::new();
        for &tri in &tris {
            match self.lookup_trigram(tri) {
                TrigramLookup::Missing => return Some(Vec::new()),
                TrigramLookup::Overflow => {}
                TrigramLookup::Postings(slice) => lists.push(slice),
            }
        }
        if lists.is_empty() {
            return None;
        }

        lists.sort_unstable_by_key(|s| s.len());
        let k = lists.len().min(3);
        let mut buckets = TierBuckets::new(max_candidates);
        if k == 1 {
            for &id in lists[0] {
                if self.eval_entry_into(id, mq, norm, &mut buckets) {
                    break;
                }
            }
        } else if k == 2 {
            intersect_two(lists[0], lists[1], |id| {
                self.eval_entry_into(id, mq, norm, &mut buckets)
            });
        } else {
            intersect_three(lists[0], lists[1], lists[2], |id| {
                self.eval_entry_into(id, mq, norm, &mut buckets)
            });
        }
        Some(buckets.finish())
    }

    fn search_multi_token(&self, tokens: &[&str], max_candidates: usize) -> Vec<ScoredIdx> {
        let mut uniq: Vec<&[u8]> = Vec::with_capacity(tokens.len().min(32));
        for &t in tokens {
            let tb = t.as_bytes();
            if !tb.is_empty() && !uniq.contains(&tb) {
                uniq.push(tb);
                if uniq.len() >= 32 {
                    break;
                }
            }
        }
        if uniq.is_empty() {
            return Vec::new();
        }
        let has_path_token = uniq
            .iter()
            .any(|t| t.iter().any(|&b| b == b'\\' || b == b'/' || b == b':'));

        let mut results = if !has_path_token {
            self.search_multi_token_in_name(&uniq, max_candidates)
        } else {
            Vec::new()
        };

        if results.len() >= max_candidates {
            return results;
        }

        let remaining = max_candidates.saturating_sub(results.len());
        let mut existing: HashSet<u32> = HashSet::with_capacity(results.len() * 2);
        for item in &results {
            existing.insert(item.idx);
        }
        let path_hits = self.search_multi_token_in_path(&uniq, remaining, &existing);
        results.extend(path_hits);
        results
    }

    fn search_multi_token_in_name(&self, tokens: &[&[u8]], max_candidates: usize) -> Vec<ScoredIdx> {
        let mut lists: Vec<&[u32]> = Vec::new();
        let mut any_missing = false;

        if !self.tri_keys().is_empty() {
            let mut tris = Vec::with_capacity(16);
            'outer: for &tok in tokens {
                if tok.len() < 3 {
                    continue;
                }
                extract_unique_trigrams(tok, &mut tris);
                for &tri in &tris {
                    match self.lookup_trigram(tri) {
                        TrigramLookup::Missing => {
                            any_missing = true;
                            break 'outer;
                        }
                        TrigramLookup::Overflow => {}
                        TrigramLookup::Postings(slice) => lists.push(slice),
                    }
                }
            }
        }

        if any_missing {
            return Vec::new();
        }

        if !lists.is_empty() {
            lists.sort_unstable_by_key(|s| s.len());
            let mut buckets = TierBuckets::new(max_candidates);
            let k = lists.len().min(3);
            if k == 1 {
                for &id in lists[0] {
                    if self.eval_multi_name_into(id, tokens, &mut buckets) {
                        break;
                    }
                }
            } else if k == 2 {
                intersect_two(lists[0], lists[1], |id| {
                    self.eval_multi_name_into(id, tokens, &mut buckets)
                });
            } else {
                intersect_three(lists[0], lists[1], lists[2], |id| {
                    self.eval_multi_name_into(id, tokens, &mut buckets)
                });
            }
            return buckets.finish();
        }

        let n = self.entries().len();
        let workers = thread::available_parallelism()
            .map(|p| p.get())
            .unwrap_or(4)
            .min(8);
        if n < 32_768 || workers <= 1 {
            let mut buckets = TierBuckets::new(max_candidates);
            self.scan_multi_name_range(0, n, tokens, &mut buckets);
            return buckets.finish();
        }
        let chunk = (n + workers - 1) / workers;
        let parts: Vec<TierBuckets> = thread::scope(|s| {
            let mut handles = Vec::with_capacity(workers);
            for w in 0..workers {
                let start = w * chunk;
                if start >= n {
                    break;
                }
                let end = (start + chunk).min(n);
                handles.push(s.spawn(move || {
                    let mut buckets = TierBuckets::new(max_candidates);
                    self.scan_multi_name_range(start, end, tokens, &mut buckets);
                    buckets
                }));
            }
            handles.into_iter().filter_map(|h| h.join().ok()).collect()
        });
        let mut merged = TierBuckets::new(max_candidates);
        for part in parts {
            merged.merge(part);
        }
        merged.finish()
    }

    #[inline]
    fn scan_multi_name_range(
        &self,
        start: usize,
        end: usize,
        tokens: &[&[u8]],
        buckets: &mut TierBuckets,
    ) {
        let entries = &self.entries()[start..end];
        for (offset, &e) in entries.iter().enumerate() {
            let (lower, pinyin) = self.entry_lower_and_pinyin(e);
            if let Some((score, tier)) = score_multi_name_with_pinyin(lower, pinyin, tokens, e.is_dir()) {
                if buckets.push(
                    tier,
                    ScoredIdx {
                        idx: (start + offset) as u32,
                        score,
                    },
                ) {
                    return;
                }
            }
        }
    }

    #[inline]
    fn eval_multi_name_into(&self, id: u32, tokens: &[&[u8]], buckets: &mut TierBuckets) -> bool {
        let e = self.entries()[id as usize];
        let (lower, pinyin) = self.entry_lower_and_pinyin(e);
        if let Some((score, tier)) = score_multi_name_with_pinyin(lower, pinyin, tokens, e.is_dir()) {
            return buckets.push(tier, ScoredIdx { idx: id, score });
        }
        false
    }

    fn search_multi_token_in_path(
        &self,
        tokens: &[&[u8]],
        max_candidates: usize,
        exclude: &HashSet<u32>,
    ) -> Vec<ScoredIdx> {
        let dir_count = self.dirs().len();
        if max_candidates == 0 || tokens.is_empty() || dir_count == 0 {
            return Vec::new();
        }
        let norm_tokens: Vec<Vec<u8>> = tokens
            .iter()
            .map(|t| t.iter().map(|&b| if b == b'/' { b'\\' } else { b }).collect())
            .collect();
        let tok_exact_bytes: Vec<bool> = norm_tokens
            .iter()
            .map(|t| !t.iter().any(|&b| b.is_ascii_alphabetic() || b == b'\\'))
            .collect();
        let all_mask: u32 = if norm_tokens.len() >= 32 {
            u32::MAX
        } else {
            (1u32 << norm_tokens.len()) - 1
        };

        let workers = thread::available_parallelism()
            .map(|p| p.get())
            .unwrap_or(4)
            .min(8);

        let mut dir_masks = vec![0u32; dir_count];
        let any_dir_hit = if dir_count < 4096 || workers <= 1 {
            let mut hit = false;
            for i in 0..dir_count {
                let m = compute_dir_mask(self.dir_bytes(i as u32), &norm_tokens, &tok_exact_bytes);
                if m != 0 {
                    dir_masks[i] = m;
                    hit = true;
                }
            }
            hit
        } else {
            let dchunk = (dir_count + workers - 1) / workers;
            let norm_ref = &norm_tokens;
            let exact_ref = &tok_exact_bytes;
            let flags: Vec<bool> = thread::scope(|s| {
                let mut handles = Vec::with_capacity(workers);
                for (w, slice) in dir_masks.chunks_mut(dchunk).enumerate() {
                    let base = w * dchunk;
                    handles.push(s.spawn(move || {
                        let mut local_hit = false;
                        for (off, slot) in slice.iter_mut().enumerate() {
                            let m = compute_dir_mask(
                                self.dir_bytes((base + off) as u32),
                                norm_ref,
                                exact_ref,
                            );
                            if m != 0 {
                                *slot = m;
                                local_hit = true;
                            }
                        }
                        local_hit
                    }));
                }
                handles.into_iter().filter_map(|h| h.join().ok()).collect()
            });
            flags.into_iter().any(|b| b)
        };

        if !any_dir_hit {
            return Vec::new();
        }

        let entries = self.entries();
        let n = entries.len();
        let chunk = ((n + workers - 1) / workers).max(1);

        let parts: Vec<TierBuckets> = thread::scope(|s| {
            let mut handles = Vec::with_capacity(workers);
            for w in 0..workers {
                let start = w * chunk;
                if start >= n {
                    break;
                }
                let end = (start + chunk).min(n);
                let dir_masks_ref = &dir_masks;
                let norm_tokens_ref = &norm_tokens;
                handles.push(s.spawn(move || {
                    let mut buckets = TierBuckets::new(max_candidates);
                    for idx in start..end {
                        let e = entries[idx];
                        let dmask = dir_masks_ref.get(e.dir_id as usize).copied().unwrap_or(0);
                        if dmask == 0 {
                            continue;
                        }
                        let id = idx as u32;
                        if exclude.contains(&id) {
                            continue;
                        }
                        let missing = all_mask & !dmask;
                        let (lower, pinyin) = self.entry_lower_and_pinyin(e);
                        let mut name_hits = 0u32;
                        let mut ok = true;
                        for (ti, nt) in norm_tokens_ref.iter().enumerate() {
                            let bit = 1u32 << ti;
                            let hit_name = contains_bytes(lower, nt)
                                || (!pinyin.is_empty() && contains_bytes(pinyin, nt));
                            if (missing & bit) != 0 {
                                if hit_name {
                                    name_hits += 1;
                                } else {
                                    ok = false;
                                    break;
                                }
                            } else if hit_name {
                                name_hits += 1;
                            }
                        }
                        if !ok {
                            continue;
                        }
                        let (mut score, tier) = if name_hits > 0 {
                            (64.0 + (name_hits.min(4) as f64), 1)
                        } else {
                            (50.0, 2)
                        };
                        if !e.is_dir() {
                            score += 1.0;
                        }
                        if buckets.push(tier, ScoredIdx { idx: id, score }) {
                            break;
                        }
                    }
                    buckets
                }));
            }
            handles.into_iter().filter_map(|h| h.join().ok()).collect()
        });

        let mut merged = TierBuckets::new(max_candidates);
        for part in parts {
            merged.merge(part);
        }
        merged.finish()
    }

    fn search_parallel_scan(
        &self,
        mq: &[u8],
        norm: &[u8],
        max_candidates: usize,
    ) -> Vec<ScoredIdx> {
        let n = self.entries().len();
        let workers = thread::available_parallelism()
            .map(|p| p.get())
            .unwrap_or(4)
            .min(8);

        if n < 32_768 || workers <= 1 {
            let mut buckets = TierBuckets::new(max_candidates);
            self.scan_range(0, n, mq, norm, &mut buckets);
            return buckets.finish();
        }

        let chunk = (n + workers - 1) / workers;
        let parts: Vec<TierBuckets> = thread::scope(|s| {
            let mut handles = Vec::with_capacity(workers);
            for w in 0..workers {
                let start = w * chunk;
                if start >= n {
                    break;
                }
                let end = (start + chunk).min(n);
                handles.push(s.spawn(move || {
                    let mut buckets = TierBuckets::new(max_candidates);
                    self.scan_range(start, end, mq, norm, &mut buckets);
                    buckets
                }));
            }
            handles.into_iter().filter_map(|h| h.join().ok()).collect()
        });

        let mut merged = TierBuckets::new(max_candidates);
        for part in parts {
            merged.merge(part);
        }
        merged.finish()
    }

    fn search_path_like(
        &self,
        mq: &[u8],
        norm: &[u8],
        max_candidates: usize,
    ) -> Vec<ScoredIdx> {
        let norm_win: Vec<u8> = norm
            .iter()
            .map(|&b| if b == b'/' { b'\\' } else { b })
            .collect();

        let dir_count = self.dirs().len();
        let mut dir_matches = vec![false; dir_count];
        for i in 0..dir_count {
            if contains_ascii_fold_slash(self.dir_bytes(i as u32), &norm_win) {
                dir_matches[i] = true;
            }
        }

        let entries = self.entries();
        let n = entries.len();
        let workers = thread::available_parallelism()
            .map(|p| p.get())
            .unwrap_or(4)
            .min(8);
        let chunk = ((n + workers - 1) / workers).max(1);

        let parts: Vec<TierBuckets> = thread::scope(|s| {
            let mut handles = Vec::with_capacity(workers);
            for w in 0..workers {
                let start = w * chunk;
                if start >= n {
                    break;
                }
                let end = (start + chunk).min(n);
                let dir_matches_ref = &dir_matches;
                let norm_win_ref = &norm_win;
                handles.push(s.spawn(move || {
                    let mut buckets = TierBuckets::new(max_candidates);
                    let mut full_buf = Vec::with_capacity(256);
                    for idx in start..end {
                        let e = entries[idx];
                        let matched_dir = dir_matches_ref
                            .get(e.dir_id as usize)
                            .copied()
                            .unwrap_or(false);
                        let (lower, _) = self.entry_lower_and_pinyin(e);
                        let matched = if matched_dir {
                            true
                        } else if !mq.is_empty() && !contains_bytes(lower, mq) {
                            false
                        } else {
                            let d = self.dir_bytes(e.dir_id);
                            full_buf.clear();
                            full_buf.extend_from_slice(d);
                            if !matches!(d.last(), Some(b'\\') | Some(b'/')) {
                                full_buf.push(b'\\');
                            }
                            full_buf.extend_from_slice(lower);
                            contains_ascii_fold_slash(&full_buf, norm_win_ref)
                        };
                        if !matched {
                            continue;
                        }
                        let (mut score, mut tier) = score_tier_bytes(lower, mq);
                        if lower == norm {
                            score += 6.0;
                            tier = 0;
                        }
                        if !e.is_dir() {
                            score += 1.0;
                        }
                        if buckets.push(tier, ScoredIdx { idx: idx as u32, score }) {
                            break;
                        }
                    }
                    buckets
                }));
            }
            handles.into_iter().filter_map(|h| h.join().ok()).collect()
        });

        let mut merged = TierBuckets::new(max_candidates);
        for part in parts {
            merged.merge(part);
        }
        merged.finish()
    }

    #[inline]
    fn scan_range(
        &self,
        start: usize,
        end: usize,
        mq: &[u8],
        norm: &[u8],
        buckets: &mut TierBuckets,
    ) {
        let entries = &self.entries()[start..end];
        for (offset, &e) in entries.iter().enumerate() {
            if let Some((score, tier)) = self.score_single_entry(e, mq, norm) {
                if buckets.push(
                    tier,
                    ScoredIdx {
                        idx: (start + offset) as u32,
                        score,
                    },
                ) {
                    return;
                }
            }
        }
    }

    #[inline]
    fn eval_entry_into(
        &self,
        id: u32,
        mq: &[u8],
        norm: &[u8],
        buckets: &mut TierBuckets,
    ) -> bool {
        let e = self.entries()[id as usize];
        if let Some((score, tier)) = self.score_single_entry(e, mq, norm) {
            return buckets.push(tier, ScoredIdx { idx: id, score });
        }
        false
    }

    #[inline]
    fn score_single_entry(&self, e: Entry, mq: &[u8], norm: &[u8]) -> Option<(f64, u8)> {
        let (lower, pinyin) = self.entry_lower_and_pinyin(e);
        if contains_bytes(lower, mq) {
            let (mut score, mut tier) = score_tier_bytes(lower, mq);
            if lower == norm {
                score += 6.0;
                tier = 0;
            }
            if !e.is_dir() {
                score += 1.0;
            }
            return Some((score, tier));
        }
        if !pinyin.is_empty() && contains_bytes(pinyin, mq) {
            let (mut score, tier) = if pinyin == mq {
                (84.0, 1)
            } else if pinyin.starts_with(mq) {
                (78.0, 1)
            } else {
                (68.0, 2)
            };
            if !e.is_dir() {
                score += 1.0;
            }
            return Some((score, tier));
        }
        None
    }
}

fn score_tail_entry(
    t: &TailEntry,
    normalized: &str,
    tokens: &[&str],
    path_like: bool,
) -> Option<f64> {
    if tokens.len() >= 2 {
        let tok_bytes: Vec<&[u8]> = tokens.iter().map(|s| s.as_bytes()).collect();
        if let Some((score, _)) = score_multi_name_with_pinyin(
            t.lower_name.as_bytes(),
            t.pinyin.as_bytes(),
            &tok_bytes,
            t.is_dir,
        ) {
            return Some(score);
        }
        let mut name_hits = 0u32;
        for &tok in tokens {
            let in_name = t.lower_name.contains(tok) || (!t.pinyin.is_empty() && t.pinyin.contains(tok));
            if in_name {
                name_hits += 1;
            } else if !t.lower_path.contains(tok) {
                return None;
            }
        }
        let base = if name_hits > 0 { 64.0 + name_hits.min(4) as f64 } else { 50.0 };
        return Some(base + if t.is_dir { 0.0 } else { 1.0 });
    }
    if path_like {
        if t.lower_path.contains(normalized) {
            return Some(72.0 + if t.is_dir { 0.0 } else { 1.0 });
        }
        return None;
    }
    if t.lower_name == normalized {
        return Some(101.0 + if t.is_dir { 0.0 } else { 1.0 });
    }
    if t.lower_name.starts_with(normalized) {
        return Some(88.0 + if t.is_dir { 0.0 } else { 1.0 });
    }
    if t.lower_name.contains(normalized) {
        return Some(72.0 + if t.is_dir { 0.0 } else { 1.0 });
    }
    if !t.pinyin.is_empty() && t.pinyin.contains(normalized) {
        let base = if t.pinyin == normalized {
            84.0
        } else if t.pinyin.starts_with(normalized) {
            78.0
        } else {
            68.0
        };
        return Some(base + if t.is_dir { 0.0 } else { 1.0 });
    }
    None
}

enum TrigramLookup<'a> {
    Missing,
    Overflow,
    Postings(&'a [u32]),
}

#[derive(Clone, Copy, Debug)]
struct ScoredIdx {
    idx: u32,
    score: f64,
}

struct TierBuckets {
    max_candidates: usize,
    exact: Vec<ScoredIdx>,
    prefix: Vec<ScoredIdx>,
    contains: Vec<ScoredIdx>,
}

impl TierBuckets {
    fn new(max_candidates: usize) -> Self {
        Self {
            max_candidates,
            exact: Vec::new(),
            prefix: Vec::new(),
            contains: Vec::new(),
        }
    }

    #[inline]
    fn push(&mut self, tier: u8, item: ScoredIdx) -> bool {
        match tier {
            0 => {
                if self.exact.len() < self.max_candidates {
                    self.exact.push(item);
                }
                self.exact.len() >= self.max_candidates
            }
            1 => {
                if self.exact.len() + self.prefix.len() < self.max_candidates {
                    self.prefix.push(item);
                }
                false
            }
            _ => {
                if self.exact.len() + self.prefix.len() + self.contains.len() < self.max_candidates {
                    self.contains.push(item);
                }
                false
            }
        }
    }

    fn merge(&mut self, other: TierBuckets) {
        for item in other.exact {
            if self.exact.len() >= self.max_candidates {
                break;
            }
            self.exact.push(item);
        }
        for item in other.prefix {
            if self.exact.len() + self.prefix.len() >= self.max_candidates {
                break;
            }
            self.prefix.push(item);
        }
        for item in other.contains {
            if self.exact.len() + self.prefix.len() + self.contains.len() >= self.max_candidates {
                break;
            }
            self.contains.push(item);
        }
    }

    fn finish(self) -> Vec<ScoredIdx> {
        let total = (self.exact.len() + self.prefix.len() + self.contains.len())
            .min(self.max_candidates);
        let mut out = Vec::with_capacity(total);
        for bucket in [self.exact, self.prefix, self.contains] {
            let rem = self.max_candidates.saturating_sub(out.len());
            if rem == 0 {
                break;
            }
            let take = bucket.len().min(rem);
            out.extend_from_slice(&bucket[..take]);
        }
        out
    }
}

/// Builder that deduplicates parent directories, computes CJK pinyin initials, and builds CSR trigrams.
pub struct ArenaBuilder {
    volumes: Vec<String>,
    volume_set: HashSet<String>,
    dirs: Vec<DirEntry>,
    dir_buf: Vec<u8>,
    dir_map: HashMap<String, u32>,
    names_buf: Vec<u8>,
    entries: Vec<Entry>,
    py_scratch: Vec<u8>,
}

impl ArenaBuilder {
    pub fn with_capacity(entry_cap: usize) -> Self {
        Self {
            volumes: Vec::new(),
            volume_set: HashSet::new(),
            dirs: Vec::with_capacity((entry_cap / 8).max(256)),
            dir_buf: Vec::with_capacity((entry_cap * 8).max(4096)),
            dir_map: HashMap::with_capacity((entry_cap / 8).max(256)),
            names_buf: Vec::with_capacity((entry_cap * 24).max(8192)),
            entries: Vec::with_capacity(entry_cap),
            py_scratch: Vec::with_capacity(128),
        }
    }

    pub fn add_volume(&mut self, vol: &str) {
        let key = vol.to_ascii_uppercase();
        if !key.is_empty() && self.volume_set.insert(key.clone()) {
            self.volumes.push(key);
        }
    }

    pub fn intern_dir(&mut self, dir: &str) -> u32 {
        if let Some(&id) = self.dir_map.get(dir) {
            return id;
        }
        let id = self.dirs.len() as u32;
        let off = self.dir_buf.len() as u32;
        let len = dir.len().min(u16::MAX as usize) as u16;
        self.dir_buf.extend_from_slice(&dir.as_bytes()[..len as usize]);
        self.dirs.push(DirEntry { off, len, _pad: 0 });
        self.dir_map.insert(dir.to_string(), id);
        id
    }

    pub fn push_with_dir_id(&mut self, dir_id: u32, name: &str, is_dir: bool) {
        push_entry_to_arenas(
            &mut self.names_buf,
            &mut self.entries,
            &mut self.py_scratch,
            dir_id,
            name,
            is_dir,
        );
    }

    pub fn push_path(&mut self, full_path: &str, is_dir: bool) {
        let trimmed = full_path.trim();
        if trimmed.is_empty() {
            return;
        }
        let (dir, name) = split_dir_name(trimmed);
        if name.is_empty() {
            return;
        }
        if let Some(vol) = extract_volume_root(trimmed) {
            self.add_volume(&vol);
        }
        let dir_id = self.intern_dir(dir);
        self.push_with_dir_id(dir_id, name, is_dir);
    }

    pub fn finish(mut self) -> ArenaIndex {
        self.volumes.sort();
        self.dirs.shrink_to_fit();
        self.dir_buf.shrink_to_fit();
        self.names_buf.shrink_to_fit();
        self.entries.shrink_to_fit();
        let (tri_keys, tri_starts, tri_lens, tri_postings) =
            build_trigrams(&self.names_buf, &self.entries);
        ArenaIndex::from_owned_parts(
            self.volumes,
            self.dirs,
            self.dir_buf,
            self.names_buf,
            self.entries,
            tri_keys,
            tri_starts,
            tri_lens,
            tri_postings,
        )
    }
}

fn build_trigrams(names_buf: &[u8], entries: &[Entry]) -> (Vec<u32>, Vec<u32>, Vec<u32>, Vec<u32>) {
    let n = entries.len();
    if n == 0 {
        return (Vec::new(), Vec::new(), Vec::new(), Vec::new());
    }
    let overflow_limit = (n / 8).max(32_768) as u32;
    let mut counts: HashMap<u32, u32> = HashMap::with_capacity((n / 4).clamp(1024, 262_144));
    let mut local_tris: Vec<u32> = Vec::with_capacity(64);

    for e in entries {
        let start = e.lower_off as usize;
        let end = start.saturating_add(e.lower_len());
        if end > names_buf.len() || end.saturating_sub(start) < 3 {
            continue;
        }
        extract_blob_trigrams(&names_buf[start..end], &mut local_tris);
        for &tri in &local_tris {
            let c = counts.entry(tri).or_insert(0);
            if *c <= overflow_limit {
                *c += 1;
            }
        }
    }

    let mut keys: Vec<u32> = counts.keys().copied().collect();
    keys.sort_unstable();

    let mut starts = Vec::with_capacity(keys.len());
    let mut lens = Vec::with_capacity(keys.len());
    let mut total_postings: usize = 0;

    for &k in &keys {
        let c = counts[&k];
        if c > overflow_limit {
            starts.push(TRIGRAM_OVERFLOW);
            lens.push(0);
        } else {
            starts.push(total_postings as u32);
            lens.push(c);
            total_postings += c as usize;
        }
    }

    let mut write_cursors: HashMap<u32, u32> = HashMap::with_capacity(keys.len());
    for (i, &k) in keys.iter().enumerate() {
        if starts[i] != TRIGRAM_OVERFLOW {
            write_cursors.insert(k, starts[i]);
        }
    }

    let mut postings = vec![0u32; total_postings];
    for (id, e) in entries.iter().enumerate() {
        let start = e.lower_off as usize;
        let end = start.saturating_add(e.lower_len());
        if end > names_buf.len() || end.saturating_sub(start) < 3 {
            continue;
        }
        extract_blob_trigrams(&names_buf[start..end], &mut local_tris);
        let id_u32 = id as u32;
        for &tri in &local_tris {
            if let Some(pos) = write_cursors.get_mut(&tri) {
                let idx = *pos as usize;
                if idx < postings.len() {
                    postings[idx] = id_u32;
                    *pos += 1;
                }
            }
        }
    }

    (keys, starts, lens, postings)
}

fn push_entry_to_arenas(
    names_buf: &mut Vec<u8>,
    entries: &mut Vec<Entry>,
    py_scratch: &mut Vec<u8>,
    dir_id: u32,
    name: &str,
    is_dir: bool,
) -> bool {
    if name.is_empty() {
        return false;
    }
    let name_bytes = name.as_bytes();
    let name_len = name_bytes.len().min(u16::MAX as usize);
    let name_slice = &name_bytes[..name_len];
    let name_off = names_buf.len();
    if name_off > u32::MAX as usize {
        return false;
    }
    names_buf.extend_from_slice(name_slice);

    let has_pinyin = if name_slice.is_ascii() {
        false
    } else {
        to_pinyin_initials(name, py_scratch);
        !py_scratch.is_empty()
    };

    let (lower_off, lower_len, lower_same) = if !has_pinyin && is_already_lowercase_ascii(name_slice) {
        (name_off as u32, name_len as u16, true)
    } else if !has_pinyin && name_slice.is_ascii() {
        let lo = names_buf.len();
        if lo > u32::MAX as usize {
            return false;
        }
        names_buf.reserve(name_len);
        for &b in name_slice {
            names_buf.push(b.to_ascii_lowercase());
        }
        (lo as u32, name_len as u16, false)
    } else {
        let lowered = name.to_lowercase();
        let lb = lowered.as_bytes();
        if !has_pinyin && lb == name_slice {
            (name_off as u32, name_len as u16, true)
        } else {
            let lo = names_buf.len();
            if lo > u32::MAX as usize {
                return false;
            }
            let max_total = 0x3FFFusize;
            if has_pinyin && lb.len() + 1 + py_scratch.len() <= max_total {
                names_buf.extend_from_slice(lb);
                names_buf.push(0);
                names_buf.extend_from_slice(py_scratch);
                (lo as u32, (lb.len() + 1 + py_scratch.len()) as u16, false)
            } else {
                let ll = lb.len().min(max_total);
                names_buf.extend_from_slice(&lb[..ll]);
                (lo as u32, ll as u16, false)
            }
        }
    };

    entries.push(Entry::new(
        dir_id,
        name_off as u32,
        name_len as u16,
        lower_off,
        lower_len,
        is_dir,
        lower_same,
    ));
    true
}

#[inline]
fn is_already_lowercase_ascii(bytes: &[u8]) -> bool {
    for &b in bytes {
        if b > 0x7F || (b'A'..=b'Z').contains(&b) {
            return false;
        }
    }
    true
}

/// Extracts unique 3-byte trigrams from `lower_name` AND optional `\0`-separated `pinyin_initials`,
/// skipping any window that straddles the `\0` delimiter.
#[inline]
fn extract_blob_trigrams(blob: &[u8], out: &mut Vec<u32>) {
    out.clear();
    if let Some(sep) = blob.iter().position(|&b| b == 0) {
        for w in blob[..sep].windows(3) {
            out.push((w[0] as u32) | ((w[1] as u32) << 8) | ((w[2] as u32) << 16));
        }
        for w in blob[sep + 1..].windows(3) {
            out.push((w[0] as u32) | ((w[1] as u32) << 8) | ((w[2] as u32) << 16));
        }
    } else {
        for w in blob.windows(3) {
            out.push((w[0] as u32) | ((w[1] as u32) << 8) | ((w[2] as u32) << 16));
        }
    }
    if out.len() > 1 {
        out.sort_unstable();
        out.dedup();
    }
}

#[inline]
pub fn extract_unique_trigrams(bytes: &[u8], out: &mut Vec<u32>) {
    out.clear();
    if bytes.len() < 3 {
        return;
    }
    for w in bytes.windows(3) {
        let tri = (w[0] as u32) | ((w[1] as u32) << 8) | ((w[2] as u32) << 16);
        out.push(tri);
    }
    if out.len() > 1 {
        out.sort_unstable();
        out.dedup();
    }
}

#[inline]
fn intersect_two<F>(a: &[u32], b: &[u32], mut on_hit: F)
where
    F: FnMut(u32) -> bool,
{
    if b.len() > a.len().saturating_mul(8) {
        let mut lo = 0usize;
        for &x in a {
            match b[lo..].binary_search(&x) {
                Ok(pos) => {
                    lo += pos + 1;
                    if on_hit(x) {
                        return;
                    }
                }
                Err(pos) => {
                    lo += pos;
                    if lo >= b.len() {
                        return;
                    }
                }
            }
        }
        return;
    }
    let (mut i, mut j) = (0usize, 0usize);
    while i < a.len() && j < b.len() {
        let va = a[i];
        let vb = b[j];
        if va == vb {
            if on_hit(va) {
                return;
            }
            i += 1;
            j += 1;
        } else if va < vb {
            i += 1;
        } else {
            j += 1;
        }
    }
}

#[inline]
fn intersect_three<F>(a: &[u32], b: &[u32], c: &[u32], mut on_hit: F)
where
    F: FnMut(u32) -> bool,
{
    let mut lb = 0usize;
    let mut lc = 0usize;
    for &x in a {
        if b.len() - lb > 16 {
            match b[lb..].binary_search(&x) {
                Ok(pos) => lb += pos + 1,
                Err(pos) => {
                    lb += pos;
                    if lb >= b.len() {
                        return;
                    }
                    continue;
                }
            }
        } else {
            while lb < b.len() && b[lb] < x {
                lb += 1;
            }
            if lb >= b.len() {
                return;
            }
            if b[lb] != x {
                continue;
            }
            lb += 1;
        }
        if c.len() - lc > 16 {
            match c[lc..].binary_search(&x) {
                Ok(pos) => lc += pos + 1,
                Err(pos) => {
                    lc += pos;
                    if lc >= c.len() {
                        return;
                    }
                    continue;
                }
            }
        } else {
            while lc < c.len() && c[lc] < x {
                lc += 1;
            }
            if lc >= c.len() {
                return;
            }
            if c[lc] != x {
                continue;
            }
            lc += 1;
        }
        if on_hit(x) {
            return;
        }
    }
}

#[inline]
fn score_tier_bytes(lower_name: &[u8], mq: &[u8]) -> (f64, u8) {
    if lower_name == mq {
        (95.0, 0)
    } else if lower_name.starts_with(mq) {
        (88.0, 1)
    } else {
        (72.0, 2)
    }
}

#[inline]
fn score_multi_name_with_pinyin(
    lower_name: &[u8],
    pinyin: &[u8],
    tokens: &[&[u8]],
    is_dir: bool,
) -> Option<(f64, u8)> {
    // First try direct literal match on lower_name
    if let Some(res) = score_multi_name_slice(lower_name, tokens, is_dir, 0.0) {
        return Some(res);
    }
    // Otherwise allow matching each token against either lower_name or pinyin initials
    if pinyin.is_empty() {
        return None;
    }
    let mut in_order = true;
    let mut prev_pos: usize = 0;
    let mut used_pinyin = false;
    for (i, &tok) in tokens.iter().enumerate() {
        if let Some(pos) = find_bytes(lower_name, tok) {
            if i > 0 && !used_pinyin && pos < prev_pos {
                in_order = false;
            }
            prev_pos = pos + tok.len();
        } else if let Some(ppos) = find_bytes(pinyin, tok) {
            used_pinyin = true;
            if i > 0 && ppos < prev_pos {
                in_order = false;
            }
            prev_pos = ppos + tok.len();
        } else {
            return None;
        }
    }
    let starts_first = lower_name.starts_with(tokens[0]) || pinyin.starts_with(tokens[0]);
    let (mut score, tier) = if starts_first {
        (78.0, 1)
    } else {
        (70.0, 2)
    };
    if in_order {
        score += 3.0;
    }
    if !is_dir {
        score += 1.0;
    }
    Some((score, tier))
}

#[inline]
fn score_multi_name_slice(
    target: &[u8],
    tokens: &[&[u8]],
    is_dir: bool,
    penalty: f64,
) -> Option<(f64, u8)> {
    let mut in_order = true;
    let mut prev_pos: usize = 0;
    let mut total_tok_len: usize = 0;
    for (i, &tok) in tokens.iter().enumerate() {
        let pos = find_bytes(target, tok)?;
        if i > 0 && pos < prev_pos {
            in_order = false;
        }
        prev_pos = pos + tok.len();
        total_tok_len += tok.len();
    }
    let starts_first = target.starts_with(tokens[0]);
    let (mut score, tier) = if starts_first {
        (86.0 - penalty, 0)
    } else {
        (76.0 - penalty, 1)
    };
    if in_order {
        score += 4.0;
    }
    if !target.is_empty() && total_tok_len * 2 >= target.len() {
        score += 2.0;
    }
    if !is_dir {
        score += 1.0;
    }
    Some((score, tier))
}

#[inline]
fn find_bytes(haystack: &[u8], needle: &[u8]) -> Option<usize> {
    let nlen = needle.len();
    if nlen == 0 {
        return Some(0);
    }
    if nlen > haystack.len() {
        return None;
    }
    let first = needle[0];
    let last = needle[nlen - 1];
    let last_idx = nlen - 1;
    let limit = haystack.len() - nlen;
    let mut i = 0usize;
    while i <= limit {
        if haystack[i] == first && haystack[i + last_idx] == last {
            if nlen <= 2 || &haystack[i + 1..i + last_idx] == &needle[1..last_idx] {
                return Some(i);
            }
        }
        i += 1;
    }
    None
}

#[inline]
pub fn contains_bytes(haystack: &[u8], needle: &[u8]) -> bool {
    find_bytes(haystack, needle).is_some()
}

#[inline]
fn compute_dir_mask(dir: &[u8], norm_tokens: &[Vec<u8>], tok_exact_bytes: &[bool]) -> u32 {
    let mut m = 0u32;
    for (ti, nt) in norm_tokens.iter().enumerate() {
        let matched = if tok_exact_bytes[ti] {
            contains_bytes(dir, nt)
        } else {
            contains_ascii_fold_slash(dir, nt)
        };
        if matched {
            m |= 1u32 << ti;
        }
    }
    m
}

#[inline]
fn contains_ascii_fold_slash(haystack: &[u8], lower_needle: &[u8]) -> bool {
    let nlen = lower_needle.len();
    if nlen == 0 {
        return true;
    }
    if nlen > haystack.len() {
        return false;
    }
    let first = lower_needle[0];
    let last = lower_needle[nlen - 1];
    let last_idx = nlen - 1;
    let limit = haystack.len() - nlen;
    for start in 0..=limit {
        let mut b0 = haystack[start].to_ascii_lowercase();
        if b0 == b'/' {
            b0 = b'\\';
        }
        if b0 != first {
            continue;
        }
        if nlen > 1 {
            let mut bl = haystack[start + last_idx].to_ascii_lowercase();
            if bl == b'/' {
                bl = b'\\';
            }
            if bl != last {
                continue;
            }
        }
        let mut ok = true;
        for off in 1..last_idx {
            let mut bk = haystack[start + off].to_ascii_lowercase();
            if bk == b'/' {
                bk = b'\\';
            }
            if bk != lower_needle[off] {
                ok = false;
                break;
            }
        }
        if ok {
            return true;
        }
    }
    false
}

#[inline]
fn is_path_like(q: &str) -> bool {
    q.contains('\\') || q.contains('/') || q.contains(':')
}

fn path_basename(p: &str) -> &str {
    let trimmed = p.trim_end_matches(|c| c == '\\' || c == '/');
    match trimmed.rfind(|c| c == '\\' || c == '/') {
        Some(pos) => &trimmed[pos + 1..],
        None => trimmed,
    }
}

pub fn split_dir_name(path: &str) -> (&str, &str) {
    let trimmed = path.trim_end_matches(|c| c == '\\' || c == '/');
    match trimmed.rfind(|c| c == '\\' || c == '/') {
        Some(pos) => {
            let dir = if pos == 2 && trimmed.as_bytes()[1] == b':' {
                &trimmed[..=pos]
            } else {
                &trimmed[..pos]
            };
            (dir, &trimmed[pos + 1..])
        }
        None => ("", trimmed),
    }
}

pub fn extract_volume_root(path: &str) -> Option<String> {
    let bytes = path.as_bytes();
    if bytes.len() >= 2 && bytes[1] == b':' && bytes[0].is_ascii_alphabetic() {
        let drive = bytes[0].to_ascii_uppercase() as char;
        return Some(format!("{}:\\", drive));
    }
    None
}

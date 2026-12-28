use std::fs::{self, File};
use std::io::{self, BufWriter, Read, Seek, SeekFrom, Write};
use std::path::{Path, PathBuf};
use std::time::{SystemTime, UNIX_EPOCH};

use crate::index::{ArenaBuilder, ArenaIndex, DirEntry, Entry, MappedArena};
use crate::mmap::open_readonly;

const FCIDX_MAGIC_V2: &[u8; 8] = b"FCIDX002";
const HEADER_V2_SIZE: usize = 128;

/// Returns the canonical `.fcidx` path for a given base path.
pub fn binary_cache_path(path: &Path) -> PathBuf {
    let lower = path
        .extension()
        .and_then(|e| e.to_str())
        .unwrap_or("")
        .to_ascii_lowercase();
    if lower == "fcidx" {
        return path.to_path_buf();
    }
    let mut out = path.to_path_buf();
    out.set_extension("fcidx");
    out
}

/// Returns the `.current` pointer file path next to `base_path` (e.g. `file-index.current`).
pub fn current_pointer_path(base_path: &Path) -> PathBuf {
    let mut out = base_path.to_path_buf();
    out.set_extension("current");
    out
}

/// Returns the companion `.delta` log path for a concrete snapshot `.fcidx` file.
pub fn delta_path_for_snapshot(snapshot_path: &Path) -> PathBuf {
    let mut out = snapshot_path.to_path_buf();
    out.set_extension("delta");
    out
}

/// Resolves the active snapshot path from `file-index.current` if present.
pub fn resolve_active_snapshot(base_path: &Path) -> Option<PathBuf> {
    let ptr = current_pointer_path(base_path);
    if let Ok(raw) = fs::read_to_string(&ptr) {
        let name = raw.trim();
        if !name.is_empty() {
            let candidate = if Path::new(name).is_absolute() {
                PathBuf::from(name)
            } else {
                base_path
                    .parent()
                    .unwrap_or_else(|| Path::new("."))
                    .join(name)
            };
            if candidate.is_file() {
                return Some(candidate);
            }
        }
    }
    let direct = binary_cache_path(base_path);
    if direct.is_file() {
        return Some(direct);
    }
    None
}

/// Writes an `ArenaIndex` as a brand-new versioned `FCIDX002` snapshot, creates an empty
/// companion `.delta`, updates `file-index.current`, and best-effort prunes old snapshots.
/// Using versioned snapshot filenames guarantees zero Windows sharing violations when
/// `fancun.exe` holds a read-only `MapViewOfFile` on the previous snapshot.
pub fn publish_versioned_snapshot(base_path: &Path, idx: &ArenaIndex) -> io::Result<PathBuf> {
    let dir = base_path.parent().unwrap_or_else(|| Path::new("."));
    if !dir.as_os_str().is_empty() {
        fs::create_dir_all(dir)?;
    }
    let stem = base_path
        .file_stem()
        .and_then(|s| s.to_str())
        .unwrap_or("file-index");
    let mut ts = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_millis())
        .unwrap_or(0);
    let mut snap_name = format!("{}-{}.fcidx", stem, ts);
    let mut snap_path = dir.join(&snap_name);
    while snap_path.exists() {
        ts += 1;
        snap_name = format!("{}-{}.fcidx", stem, ts);
        snap_path = dir.join(&snap_name);
    }

    write_binary_index_v2(&snap_path, idx)?;

    // Ensure companion delta exists and starts empty for this snapshot.
    let delta_path = delta_path_for_snapshot(&snap_path);
    let _ = File::create(&delta_path);

    // Atomically update `file-index.current` (tiny file, never mmap'd).
    let ptr_path = current_pointer_path(base_path);
    let tmp_ptr = dir.join(format!("{}.current.tmp", stem));
    fs::write(&tmp_ptr, format!("{}\n", snap_name))?;
    let _ = fs::remove_file(&ptr_path);
    fs::rename(&tmp_ptr, &ptr_path)?;

    // Best-effort cleanup of older versioned snapshots & deltas (still-mapped ones are skipped safely).
    cleanup_old_snapshots(dir, stem, &snap_name);
    Ok(snap_path)
}

fn cleanup_old_snapshots(dir: &Path, stem: &str, keep_fcidx_name: &str) {
    let keep_delta = delta_path_for_snapshot(Path::new(keep_fcidx_name))
        .file_name()
        .map(|s| s.to_string_lossy().into_owned())
        .unwrap_or_default();
    let prefix = format!("{}-", stem);
    let Ok(entries) = fs::read_dir(dir) else {
        return;
    };
    for ent in entries.flatten() {
        let fname = ent.file_name().to_string_lossy().into_owned();
        if !fname.starts_with(&prefix) {
            continue;
        }
        if fname == keep_fcidx_name || fname == keep_delta {
            continue;
        }
        if fname.ends_with(".fcidx") || fname.ends_with(".delta") || fname.ends_with(".tmp") {
            let _ = fs::remove_file(ent.path());
        }
    }
}

/// Loads an `ArenaIndex` using zero-copy `mmap` (`FCIDX002`) whenever available.
/// Returns `(index, active_snapshot_path)`.
pub fn load_index_smart(base_path: &Path) -> io::Result<(ArenaIndex, PathBuf)> {
    // 1. Prefer versioned snapshot referenced by `file-index.current`.
    if let Some(active) = resolve_active_snapshot(base_path) {
        let is_newer_than_tsv = match (fs::metadata(&active), fs::metadata(base_path)) {
            (Ok(am), Ok(tm)) if active != base_path => match (am.modified(), tm.modified()) {
                (Ok(at), Ok(tt)) => at >= tt,
                _ => true,
            },
            _ => true,
        };
        if is_newer_than_tsv {
            if let Ok(idx) = mmap_binary_index_v2(&active) {
                return Ok((idx, active));
            }
        }
    }

    // 2. If target is `.tsv` (or sibling `.tsv` exists), parse it and upgrade to `FCIDX002`.
    let tsv_path = if base_path
        .extension()
        .and_then(|e| e.to_str())
        .map(|e| e.eq_ignore_ascii_case("tsv"))
        .unwrap_or(false)
    {
        base_path.to_path_buf()
    } else {
        let mut p = base_path.to_path_buf();
        p.set_extension("tsv");
        p
    };

    if tsv_path.is_file() {
        let idx = load_tsv_index(&tsv_path)?;
        if let Ok(snap) = publish_versioned_snapshot(base_path, &idx) {
            if let Ok(mapped) = mmap_binary_index_v2(&snap) {
                return Ok((mapped, snap));
            }
            return Ok((idx, snap));
        }
        return Ok((idx, tsv_path));
    }

    Err(io::Error::new(io::ErrorKind::NotFound, "index file not found"))
}

/// High-speed byte-oriented parser for legacy `file-index.tsv` (`lower_name\tis_dir\tpath\n`).
pub fn load_tsv_index(path: &Path) -> io::Result<ArenaIndex> {
    let data = fs::read(path)?;
    if data.is_empty() {
        return Err(io::Error::new(io::ErrorKind::InvalidData, "empty tsv index"));
    }
    let est_entries = (data.len() / 80).max(256);
    let mut builder = ArenaBuilder::with_capacity(est_entries);

    for raw_line in data.split(|&b| b == b'\n') {
        let line = match raw_line.last() {
            Some(b'\r') => &raw_line[..raw_line.len() - 1],
            _ => raw_line,
        };
        if line.is_empty() {
            continue;
        }
        let first_tab = match line.iter().position(|&b| b == b'\t') {
            Some(p) if p > 0 && p + 3 < line.len() => p,
            _ => continue,
        };
        let rest = &line[first_tab + 1..];
        let second_tab = match rest.iter().position(|&b| b == b'\t') {
            Some(p) if p > 0 => p,
            _ => continue,
        };
        let is_dir = rest[0] == b'1';
        let path_bytes = &rest[second_tab + 1..];
        if path_bytes.is_empty() {
            continue;
        }
        if let Ok(path_str) = std::str::from_utf8(path_bytes) {
            builder.push_path(path_str, is_dir);
        }
    }

    let index = builder.finish();
    if index.count() == 0 {
        return Err(io::Error::new(io::ErrorKind::InvalidData, "no valid entries in tsv"));
    }
    Ok(index)
}

/// Applies incremental `+` / `-` lines from `delta_path` starting at `offset`.
/// Returns the new byte offset.
pub fn apply_delta_file(idx: &mut ArenaIndex, delta_path: &Path, offset: u64) -> u64 {
    let Ok(meta) = fs::metadata(delta_path) else {
        return offset;
    };
    let len = meta.len();
    if len <= offset {
        return offset;
    }
    let Ok(mut file) = File::open(delta_path) else {
        return offset;
    };
    if file.seek(SeekFrom::Start(offset)).is_err() {
        return offset;
    }
    let to_read = (len - offset) as usize;
    let mut buf = vec![0u8; to_read];
    let Ok(n) = file.read(&mut buf) else {
        return offset;
    };
    buf.truncate(n);
    // Process only up to the last complete newline so partial writes are retried next sync.
    let Some(last_nl) = buf.iter().rposition(|&b| b == b'\n') else {
        return offset;
    };
    let slice = &buf[..=last_nl];
    if let Ok(text) = std::str::from_utf8(slice) {
        let mut adds: Vec<(bool, &str)> = Vec::new();
        let mut dels: Vec<&str> = Vec::new();
        for line in text.lines() {
            if let Some(rest) = line.strip_prefix("+\t") {
                if let Some((flag, path)) = rest.split_once('\t') {
                    adds.push((flag == "1", path));
                }
            } else if let Some(path) = line.strip_prefix("-\t") {
                dels.push(path);
            }
        }
        if !dels.is_empty() {
            idx.remove_paths(&dels);
        }
        if !adds.is_empty() {
            idx.append_entries(&adds);
        }
    }
    offset + (last_nl as u64) + 1
}

#[inline]
fn align8(v: u64) -> u64 {
    (v + 7) & !7
}

/// Writes an `ArenaIndex` in 8-byte-aligned zero-copy `FCIDX002` binary format.
pub fn write_binary_index_v2(path: &Path, idx: &ArenaIndex) -> io::Result<()> {
    if let Some(parent) = path.parent() {
        if !parent.as_os_str().is_empty() {
            fs::create_dir_all(parent)?;
        }
    }
    let mut tmp = path.as_os_str().to_os_string();
    tmp.push(".tmp");
    let tmp_path = PathBuf::from(tmp);

    // Encode volumes blob
    let mut vols_blob: Vec<u8> = Vec::new();
    for v in &idx.volumes {
        vols_blob.extend_from_slice(&(v.len() as u32).to_le_bytes());
        vols_blob.extend_from_slice(v.as_bytes());
    }

    let dirs = idx.dirs();
    let dir_buf = idx.dir_buf();
    let names_buf = idx.names_buf();
    let entries = idx.entries();
    let tri_keys = idx.tri_keys();
    let tri_starts = idx.tri_starts();
    let tri_lens = idx.tri_lens();
    let tri_postings = idx.tri_postings();

    let vols_off = HEADER_V2_SIZE as u64;
    let vols_len = vols_blob.len() as u64;
    let dirs_off = align8(vols_off + vols_len);
    let dirs_bytes = (dirs.len() * std::mem::size_of::<DirEntry>()) as u64;
    let dir_buf_off = align8(dirs_off + dirs_bytes);
    let dir_buf_len = dir_buf.len() as u64;
    let names_buf_off = align8(dir_buf_off + dir_buf_len);
    let names_buf_len = names_buf.len() as u64;
    let entries_off = align8(names_buf_off + names_buf_len);
    let entries_bytes = (entries.len() * std::mem::size_of::<Entry>()) as u64;
    let tri_keys_off = align8(entries_off + entries_bytes);
    let tri_keys_bytes = (tri_keys.len() * 4) as u64;
    let tri_starts_off = align8(tri_keys_off + tri_keys_bytes);
    let tri_lens_off = align8(tri_starts_off + tri_keys_bytes);
    let tri_postings_off = align8(tri_lens_off + tri_keys_bytes);

    let mut header = [0u8; HEADER_V2_SIZE];
    header[0..8].copy_from_slice(FCIDX_MAGIC_V2);
    put_u32(&mut header, 8, idx.volumes.len() as u32);
    put_u32(&mut header, 12, dirs.len() as u32);
    put_u32(&mut header, 16, entries.len() as u32);
    put_u32(&mut header, 20, tri_keys.len() as u32);
    put_u32(&mut header, 24, tri_postings.len() as u32);
    put_u32(&mut header, 28, 0);
    put_u64(&mut header, 32, vols_off);
    put_u64(&mut header, 40, vols_len);
    put_u64(&mut header, 48, dirs_off);
    put_u64(&mut header, 56, dir_buf_off);
    put_u64(&mut header, 64, dir_buf_len);
    put_u64(&mut header, 72, names_buf_off);
    put_u64(&mut header, 80, names_buf_len);
    put_u64(&mut header, 88, entries_off);
    put_u64(&mut header, 96, tri_keys_off);
    put_u64(&mut header, 104, tri_starts_off);
    put_u64(&mut header, 112, tri_lens_off);
    put_u64(&mut header, 120, tri_postings_off);

    {
        let file = File::create(&tmp_path)?;
        let mut w = BufWriter::with_capacity(1024 * 1024, file);
        let mut pos: u64 = 0;

        w.write_all(&header)?;
        pos += HEADER_V2_SIZE as u64;

        write_padded(&mut w, &mut pos, vols_off, &vols_blob)?;
        write_padded_typed(&mut w, &mut pos, dirs_off, dirs)?;
        write_padded(&mut w, &mut pos, dir_buf_off, dir_buf)?;
        write_padded(&mut w, &mut pos, names_buf_off, names_buf)?;
        write_padded_typed(&mut w, &mut pos, entries_off, entries)?;
        write_padded_typed(&mut w, &mut pos, tri_keys_off, tri_keys)?;
        write_padded_typed(&mut w, &mut pos, tri_starts_off, tri_starts)?;
        write_padded_typed(&mut w, &mut pos, tri_lens_off, tri_lens)?;
        write_padded_typed(&mut w, &mut pos, tri_postings_off, tri_postings)?;

        w.flush()?;
    }

    let _ = fs::remove_file(path);
    fs::rename(&tmp_path, path)?;
    Ok(())
}

/// Zero-copy memory-maps an `FCIDX002` file into an `ArenaIndex`.
pub fn mmap_binary_index_v2(path: &Path) -> io::Result<ArenaIndex> {
    let view = open_readonly(path)?;
    let bytes = view.as_bytes();
    if bytes.len() < HEADER_V2_SIZE || &bytes[0..8] != FCIDX_MAGIC_V2 {
        return Err(io::Error::new(
            io::ErrorKind::InvalidData,
            "not an FCIDX002 file",
        ));
    }
    let vol_count = get_u32(bytes, 8) as usize;
    let dir_count = get_u32(bytes, 12) as usize;
    let entry_count = get_u32(bytes, 16) as usize;
    let tri_key_count = get_u32(bytes, 20) as usize;
    let tri_posting_count = get_u32(bytes, 24) as usize;

    let vols_off = get_u64(bytes, 32) as usize;
    let vols_len = get_u64(bytes, 40) as usize;
    let dirs_off = get_u64(bytes, 48) as usize;
    let dir_buf_off = get_u64(bytes, 56) as usize;
    let dir_buf_len = get_u64(bytes, 64) as usize;
    let names_buf_off = get_u64(bytes, 72) as usize;
    let names_buf_len = get_u64(bytes, 80) as usize;
    let entries_off = get_u64(bytes, 88) as usize;
    let tri_keys_off = get_u64(bytes, 96) as usize;
    let tri_starts_off = get_u64(bytes, 104) as usize;
    let tri_lens_off = get_u64(bytes, 112) as usize;
    let tri_postings_off = get_u64(bytes, 120) as usize;

    if vols_off.saturating_add(vols_len) > bytes.len() || vol_count > 1024 {
        return Err(io::Error::new(io::ErrorKind::InvalidData, "invalid volumes section"));
    }
    let mut volumes = Vec::with_capacity(vol_count);
    let mut cur = vols_off;
    let vols_end = vols_off + vols_len;
    for _ in 0..vol_count {
        if cur + 4 > vols_end {
            break;
        }
        let l = u32::from_le_bytes(bytes[cur..cur + 4].try_into().unwrap()) as usize;
        cur += 4;
        if cur + l > vols_end {
            break;
        }
        volumes.push(String::from_utf8_lossy(&bytes[cur..cur + l]).into_owned());
        cur += l;
    }

    let dirs_end = dirs_off.saturating_add(dir_count * std::mem::size_of::<DirEntry>());
    let entries_end = entries_off.saturating_add(entry_count * std::mem::size_of::<Entry>());
    let tri_bytes = tri_key_count * 4;
    let post_bytes = tri_posting_count * 4;

    let mapped = MappedArena::new(
        view,
        dirs_off..dirs_end,
        dir_buf_off..dir_buf_off.saturating_add(dir_buf_len),
        names_buf_off..names_buf_off.saturating_add(names_buf_len),
        entries_off..entries_end,
        tri_keys_off..tri_keys_off.saturating_add(tri_bytes),
        tri_starts_off..tri_starts_off.saturating_add(tri_bytes),
        tri_lens_off..tri_lens_off.saturating_add(tri_bytes),
        tri_postings_off..tri_postings_off.saturating_add(post_bytes),
    )?;
    Ok(ArenaIndex::from_mapped(volumes, mapped))
}

fn write_padded(w: &mut impl Write, pos: &mut u64, target_off: u64, data: &[u8]) -> io::Result<()> {
    if target_off > *pos {
        let pad = (target_off - *pos) as usize;
        let zeros = [0u8; 8];
        w.write_all(&zeros[..pad.min(8)])?;
        *pos = target_off;
    }
    w.write_all(data)?;
    *pos += data.len() as u64;
    Ok(())
}

fn write_padded_typed<T>(
    w: &mut impl Write,
    pos: &mut u64,
    target_off: u64,
    slice: &[T],
) -> io::Result<()> {
    let bytes = unsafe {
        std::slice::from_raw_parts(slice.as_ptr() as *const u8, std::mem::size_of_val(slice))
    };
    write_padded(w, pos, target_off, bytes)
}

#[inline]
fn put_u32(buf: &mut [u8], off: usize, v: u32) {
    buf[off..off + 4].copy_from_slice(&v.to_le_bytes());
}

#[inline]
fn put_u64(buf: &mut [u8], off: usize, v: u64) {
    buf[off..off + 8].copy_from_slice(&v.to_le_bytes());
}

#[inline]
fn get_u32(buf: &[u8], off: usize) -> u32 {
    u32::from_le_bytes(buf[off..off + 4].try_into().unwrap())
}

#[inline]
fn get_u64(buf: &[u8], off: usize) -> u64 {
    u64::from_le_bytes(buf[off..off + 8].try_into().unwrap())
}

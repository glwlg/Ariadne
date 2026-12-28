use std::fs::{self, File};
use std::io::{self, BufReader, BufWriter, Read, Write};
use std::path::{Path, PathBuf};

use crate::index::{ArenaBuilder, ArenaIndex, DirEntry, Entry};

const FCIDX_MAGIC: &[u8; 8] = b"FCIDX001";

/// Returns the `.fcidx` cache sibling path for any index path (`.tsv` or `.fcidx`).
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

/// Loads an `ArenaIndex` from `.fcidx` if up-to-date, otherwise parses `.tsv` and caches `.fcidx`.
pub fn load_index_smart(path: &Path) -> io::Result<ArenaIndex> {
    let bin_path = binary_cache_path(path);
    let is_bin_target = bin_path == path;

    if is_bin_target {
        if bin_path.is_file() {
            return read_binary_index(&bin_path);
        }
        // Fallback to sibling .tsv if .fcidx does not exist yet
        let mut tsv_path = path.to_path_buf();
        tsv_path.set_extension("tsv");
        if tsv_path.is_file() {
            let idx = load_tsv_index(&tsv_path)?;
            let _ = write_binary_index(&bin_path, &idx);
            return Ok(idx);
        }
        return Err(io::Error::new(io::ErrorKind::NotFound, "index file not found"));
    }

    // Target is .tsv; prefer .fcidx if it exists and is at least as new as .tsv
    if bin_path.is_file() {
        let bin_fresh = match (fs::metadata(&bin_path), fs::metadata(path)) {
            (Ok(bm), Ok(tm)) => match (bm.modified(), tm.modified()) {
                (Ok(bt), Ok(tt)) => bt >= tt,
                _ => false,
            },
            (Ok(_), Err(_)) => true,
            _ => false,
        };
        if bin_fresh {
            if let Ok(idx) = read_binary_index(&bin_path) {
                return Ok(idx);
            }
        }
    }

    let idx = load_tsv_index(path)?;
    let _ = write_binary_index(&bin_path, &idx);
    Ok(idx)
}

/// High-speed byte-oriented parser for Fancun `file-index.tsv` (`lower_name\tis_dir\tpath\n`).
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

/// Atomically writes an `ArenaIndex` (including pre-built CSR trigrams) to `.fcidx`.
pub fn write_binary_index(path: &Path, idx: &ArenaIndex) -> io::Result<()> {
    if let Some(parent) = path.parent() {
        if !parent.as_os_str().is_empty() {
            fs::create_dir_all(parent)?;
        }
    }
    let mut tmp = path.as_os_str().to_os_string();
    tmp.push(".tmp");
    let tmp_path = PathBuf::from(tmp);

    {
        let file = File::create(&tmp_path)?;
        let mut w = BufWriter::with_capacity(1024 * 1024, file);
        w.write_all(FCIDX_MAGIC)?;

        write_u32(&mut w, idx.volumes.len() as u32)?;
        for v in &idx.volumes {
            write_u32(&mut w, v.len() as u32)?;
            w.write_all(v.as_bytes())?;
        }

        write_u32(&mut w, idx.dirs.len() as u32)?;
        write_u64(&mut w, idx.dir_buf.len() as u64)?;
        write_u64(&mut w, idx.names_buf.len() as u64)?;
        write_u32(&mut w, idx.entries.len() as u32)?;
        write_u32(&mut w, idx.tri_keys.len() as u32)?;
        write_u32(&mut w, idx.tri_postings.len() as u32)?;

        for d in &idx.dirs {
            write_u32(&mut w, d.off)?;
            write_u16(&mut w, d.len)?;
        }
        w.write_all(&idx.dir_buf)?;
        w.write_all(&idx.names_buf)?;

        for e in &idx.entries {
            write_u32(&mut w, e.dir_id)?;
            write_u32(&mut w, e.name_off)?;
            write_u32(&mut w, e.lower_off)?;
            write_u16(&mut w, e.name_len)?;
            write_u16(&mut w, e.meta)?;
        }

        write_u32_slice(&mut w, &idx.tri_keys)?;
        write_u32_slice(&mut w, &idx.tri_starts)?;
        write_u32_slice(&mut w, &idx.tri_lens)?;
        write_u32_slice(&mut w, &idx.tri_postings)?;

        w.flush()?;
    }

    let _ = fs::remove_file(path);
    fs::rename(&tmp_path, path)?;
    Ok(())
}

/// Reads an `ArenaIndex` directly from `.fcidx` without re-parsing or rebuilding trigrams.
pub fn read_binary_index(path: &Path) -> io::Result<ArenaIndex> {
    let file = File::open(path)?;
    let mut r = BufReader::with_capacity(1024 * 1024, file);

    let mut magic = [0u8; 8];
    r.read_exact(&mut magic)?;
    if &magic != FCIDX_MAGIC {
        return Err(io::Error::new(io::ErrorKind::InvalidData, "invalid fcidx magic"));
    }

    let vol_count = read_u32(&mut r)? as usize;
    if vol_count > 1024 {
        return Err(io::Error::new(io::ErrorKind::InvalidData, "invalid volume count"));
    }
    let mut volumes = Vec::with_capacity(vol_count);
    for _ in 0..vol_count {
        let len = read_u32(&mut r)? as usize;
        if len > 4096 {
            return Err(io::Error::new(io::ErrorKind::InvalidData, "invalid volume length"));
        }
        let mut buf = vec![0u8; len];
        r.read_exact(&mut buf)?;
        volumes.push(String::from_utf8_lossy(&buf).into_owned());
    }

    let dir_count = read_u32(&mut r)? as usize;
    let dir_buf_len = read_u64(&mut r)? as usize;
    let names_buf_len = read_u64(&mut r)? as usize;
    let entry_count = read_u32(&mut r)? as usize;
    let tri_key_count = read_u32(&mut r)? as usize;
    let tri_posting_count = read_u32(&mut r)? as usize;

    let mut dirs = Vec::with_capacity(dir_count);
    for _ in 0..dir_count {
        let off = read_u32(&mut r)?;
        let len = read_u16(&mut r)?;
        dirs.push(DirEntry { off, len, _pad: 0 });
    }

    let mut dir_buf = vec![0u8; dir_buf_len];
    r.read_exact(&mut dir_buf)?;

    let mut names_buf = vec![0u8; names_buf_len];
    r.read_exact(&mut names_buf)?;

    let mut entries = Vec::with_capacity(entry_count);
    let mut ebuf = [0u8; 16];
    for _ in 0..entry_count {
        r.read_exact(&mut ebuf)?;
        entries.push(Entry {
            dir_id: u32::from_le_bytes([ebuf[0], ebuf[1], ebuf[2], ebuf[3]]),
            name_off: u32::from_le_bytes([ebuf[4], ebuf[5], ebuf[6], ebuf[7]]),
            lower_off: u32::from_le_bytes([ebuf[8], ebuf[9], ebuf[10], ebuf[11]]),
            name_len: u16::from_le_bytes([ebuf[12], ebuf[13]]),
            meta: u16::from_le_bytes([ebuf[14], ebuf[15]]),
        });
    }

    let tri_keys = read_u32_vec(&mut r, tri_key_count)?;
    let tri_starts = read_u32_vec(&mut r, tri_key_count)?;
    let tri_lens = read_u32_vec(&mut r, tri_key_count)?;
    let tri_postings = read_u32_vec(&mut r, tri_posting_count)?;

    Ok(ArenaIndex::from_raw_parts(
        volumes,
        dirs,
        dir_buf,
        names_buf,
        entries,
        tri_keys,
        tri_starts,
        tri_lens,
        tri_postings,
    ))
}

#[inline]
fn write_u16(w: &mut impl Write, v: u16) -> io::Result<()> {
    w.write_all(&v.to_le_bytes())
}

#[inline]
fn write_u32(w: &mut impl Write, v: u32) -> io::Result<()> {
    w.write_all(&v.to_le_bytes())
}

#[inline]
fn write_u64(w: &mut impl Write, v: u64) -> io::Result<()> {
    w.write_all(&v.to_le_bytes())
}

fn write_u32_slice(w: &mut impl Write, slice: &[u32]) -> io::Result<()> {
    if cfg!(target_endian = "little") {
        let bytes = unsafe {
            std::slice::from_raw_parts(slice.as_ptr() as *const u8, slice.len() * 4)
        };
        w.write_all(bytes)
    } else {
        for &v in slice {
            write_u32(w, v)?;
        }
        Ok(())
    }
}

#[inline]
fn read_u16(r: &mut impl Read) -> io::Result<u16> {
    let mut b = [0u8; 2];
    r.read_exact(&mut b)?;
    Ok(u16::from_le_bytes(b))
}

#[inline]
fn read_u32(r: &mut impl Read) -> io::Result<u32> {
    let mut b = [0u8; 4];
    r.read_exact(&mut b)?;
    Ok(u32::from_le_bytes(b))
}

#[inline]
fn read_u64(r: &mut impl Read) -> io::Result<u64> {
    let mut b = [0u8; 8];
    r.read_exact(&mut b)?;
    Ok(u64::from_le_bytes(b))
}

fn read_u32_vec(r: &mut impl Read, count: usize) -> io::Result<Vec<u32>> {
    let mut out = vec![0u32; count];
    if cfg!(target_endian = "little") {
        let bytes = unsafe {
            std::slice::from_raw_parts_mut(out.as_mut_ptr() as *mut u8, count * 4)
        };
        r.read_exact(bytes)?;
    } else {
        for slot in &mut out {
            *slot = read_u32(r)?;
        }
    }
    Ok(out)
}

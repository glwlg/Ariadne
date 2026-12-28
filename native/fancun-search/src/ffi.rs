use std::fs;
use std::panic::{catch_unwind, AssertUnwindSafe};
use std::path::{Path, PathBuf};
use std::slice;
use std::sync::RwLock;
use std::time::{Instant, SystemTime};

use crate::codec::{binary_cache_path, load_index_smart};
use crate::index::ArenaIndex;
use crate::ntfs_windows::build_ntfs_index;

struct EngineState {
    index: ArenaIndex,
    source_path: Option<PathBuf>,
    bin_path: Option<PathBuf>,
    source_sig: Option<(SystemTime, u64)>,
    bin_sig: Option<(SystemTime, u64)>,
    last_stat_check: Option<Instant>,
    last_error: String,
}

pub struct Engine {
    state: RwLock<EngineState>,
}

impl Engine {
    fn new() -> Self {
        Self {
            state: RwLock::new(EngineState {
                index: ArenaIndex::empty(),
                source_path: None,
                bin_path: None,
                source_sig: None,
                bin_sig: None,
                last_stat_check: None,
                last_error: String::new(),
            }),
        }
    }
}

fn read_utf8<'a>(ptr: *const u8, len: usize) -> Option<&'a str> {
    if len == 0 {
        return Some("");
    }
    if ptr.is_null() {
        return None;
    }
    let bytes = unsafe { slice::from_raw_parts(ptr, len) };
    std::str::from_utf8(bytes).ok()
}

fn write_out(buf: *mut u8, cap: usize, data: &[u8]) -> i64 {
    if buf.is_null() || cap == 0 {
        return 0;
    }
    let mut copy_len = data.len().min(cap);
    // Avoid splitting a multi-byte UTF-8 sequence or line when truncating
    if copy_len < data.len() {
        if let Some(nl) = data[..copy_len].iter().rposition(|&b| b == b'\n') {
            copy_len = nl + 1;
        } else {
            copy_len = 0;
        }
    }
    if copy_len > 0 {
        unsafe {
            std::ptr::copy_nonoverlapping(data.as_ptr(), buf, copy_len);
        }
    }
    copy_len as i64
}

fn file_sig(path: &Path) -> Option<(SystemTime, u64)> {
    let meta = fs::metadata(path).ok()?;
    let mtime = meta.modified().ok()?;
    Some((mtime, meta.len()))
}

#[no_mangle]
pub extern "C" fn fancun_engine_new() -> *mut Engine {
    match catch_unwind(|| Box::into_raw(Box::new(Engine::new()))) {
        Ok(ptr) => ptr,
        Err(_) => std::ptr::null_mut(),
    }
}

#[no_mangle]
pub extern "C" fn fancun_engine_free(engine: *mut Engine) {
    if engine.is_null() {
        return;
    }
    let _ = catch_unwind(AssertUnwindSafe(|| unsafe {
        drop(Box::from_raw(engine));
    }));
}

/// Loads an index file (`.fcidx` or `.tsv`) into memory. Returns entry count, or < 0 on error.
#[no_mangle]
pub extern "C" fn fancun_engine_load(
    engine: *mut Engine,
    path_ptr: *const u8,
    path_len: usize,
) -> i64 {
    if engine.is_null() {
        return -1;
    }
    catch_unwind(AssertUnwindSafe(|| {
        let Some(path_str) = read_utf8(path_ptr, path_len) else {
            return -2;
        };
        let path = PathBuf::from(path_str.trim());
        let bp = binary_cache_path(&path);
        match load_index_smart(&path) {
            Ok(idx) => {
                let count = idx.count() as i64;
                let s_sig = file_sig(&path);
                let b_sig = file_sig(&bp);
                let eng = unsafe { &*engine };
                if let Ok(mut guard) = eng.state.write() {
                    guard.index = idx;
                    guard.source_path = Some(path);
                    guard.bin_path = Some(bp);
                    guard.source_sig = s_sig;
                    guard.bin_sig = b_sig;
                    guard.last_stat_check = Some(Instant::now());
                    guard.last_error.clear();
                }
                count
            }
            Err(e) => {
                let eng = unsafe { &*engine };
                if let Ok(mut guard) = eng.state.write() {
                    guard.last_error = e.to_string();
                }
                -3
            }
        }
    }))
    .unwrap_or(-99)
}

/// Checks if the underlying `.fcidx` or `.tsv` file changed on disk (throttled to 2s) and reloads.
#[no_mangle]
pub extern "C" fn fancun_engine_sync(engine: *mut Engine) -> i64 {
    if engine.is_null() {
        return -1;
    }
    catch_unwind(AssertUnwindSafe(|| {
        let eng = unsafe { &*engine };
        let (source_opt, bin_opt, prev_s, prev_b, count, need_check) = {
            let Ok(guard) = eng.state.read() else {
                return -2;
            };
            let need = guard
                .last_stat_check
                .map(|t| t.elapsed().as_secs() >= 2)
                .unwrap_or(true);
            (
                guard.source_path.clone(),
                guard.bin_path.clone(),
                guard.source_sig,
                guard.bin_sig,
                guard.index.count() as i64,
                need,
            )
        };
        if !need_check {
            return count;
        }
        let Some(src) = source_opt else {
            return count;
        };
        let cur_s = file_sig(&src);
        let cur_b = bin_opt.as_deref().and_then(file_sig);
        let changed = (cur_s.is_some() && cur_s != prev_s) || (cur_b.is_some() && cur_b != prev_b);
        if !changed {
            if let Ok(mut guard) = eng.state.write() {
                guard.last_stat_check = Some(Instant::now());
            }
            return count;
        }
        match load_index_smart(&src) {
            Ok(idx) => {
                let new_count = idx.count() as i64;
                let s_sig = file_sig(&src);
                let b_sig = bin_opt.as_deref().and_then(file_sig);
                if let Ok(mut guard) = eng.state.write() {
                    guard.index = idx;
                    guard.source_sig = s_sig;
                    guard.bin_sig = b_sig;
                    guard.last_stat_check = Some(Instant::now());
                    guard.last_error.clear();
                }
                new_count
            }
            Err(_) => count,
        }
    }))
    .unwrap_or(-99)
}

/// Builds a fresh Windows NTFS MFT/USN index, saves it to `out_path` (`.fcidx`), and swaps it in.
#[no_mangle]
pub extern "C" fn fancun_engine_build_ntfs(
    engine: *mut Engine,
    out_path_ptr: *const u8,
    out_path_len: usize,
    filter_ptr: *const u8,
    filter_len: usize,
) -> i64 {
    if engine.is_null() {
        return -1;
    }
    catch_unwind(AssertUnwindSafe(|| {
        let Some(out_str) = read_utf8(out_path_ptr, out_path_len) else {
            return -2;
        };
        let filter_str = read_utf8(filter_ptr, filter_len).unwrap_or("");
        let out_path = binary_cache_path(&PathBuf::from(out_str.trim()));
        match build_ntfs_index(&out_path, filter_str) {
            Ok(idx) => {
                let count = idx.count() as i64;
                let sig = file_sig(&out_path);
                let eng = unsafe { &*engine };
                if let Ok(mut guard) = eng.state.write() {
                    guard.index = idx;
                    guard.source_path = Some(out_path.clone());
                    guard.bin_path = Some(out_path);
                    guard.source_sig = sig;
                    guard.bin_sig = sig;
                    guard.last_stat_check = Some(Instant::now());
                    guard.last_error.clear();
                }
                count
            }
            Err(e) => {
                let eng = unsafe { &*engine };
                if let Ok(mut guard) = eng.state.write() {
                    guard.last_error = e.to_string();
                }
                -3
            }
        }
    }))
    .unwrap_or(-99)
}

/// Appends newline-delimited `is_dir\tpath\n` entries to the live in-memory index.
#[no_mangle]
pub extern "C" fn fancun_engine_append(
    engine: *mut Engine,
    batch_ptr: *const u8,
    batch_len: usize,
) -> i64 {
    if engine.is_null() {
        return -1;
    }
    catch_unwind(AssertUnwindSafe(|| {
        let Some(text) = read_utf8(batch_ptr, batch_len) else {
            return -2;
        };
        let mut items: Vec<(bool, &str)> = Vec::new();
        for line in text.lines() {
            if let Some((flag, path)) = line.split_once('\t') {
                items.push((flag == "1", path));
            }
        }
        if items.is_empty() {
            return 0;
        }
        let eng = unsafe { &*engine };
        let Ok(mut guard) = eng.state.write() else {
            return -3;
        };
        guard.index.append_entries(&items) as i64
    }))
    .unwrap_or(-99)
}

/// Searches the live index. Writes `is_dir\tscore\tname\tpath\n` lines into `out_buf`.
#[no_mangle]
pub extern "C" fn fancun_engine_search(
    engine: *mut Engine,
    query_ptr: *const u8,
    query_len: usize,
    limit: u32,
    out_buf: *mut u8,
    out_cap: usize,
) -> i64 {
    if engine.is_null() {
        return -1;
    }
    catch_unwind(AssertUnwindSafe(|| {
        let Some(query) = read_utf8(query_ptr, query_len) else {
            return -2;
        };
        let eng = unsafe { &*engine };
        let Ok(guard) = eng.state.read() else {
            return -3;
        };
        let hits = guard.index.search(query, limit as usize);
        if hits.is_empty() {
            return 0;
        }
        let mut out = String::with_capacity(hits.len() * 96);
        for h in hits {
            out.push(if h.is_dir { '1' } else { '0' });
            out.push('\t');
            let score_int = h.score.round() as i64;
            out.push_str(&score_int.to_string());
            out.push('\t');
            out.push_str(&h.name);
            out.push('\t');
            out.push_str(&h.path);
            out.push('\n');
        }
        write_out(out_buf, out_cap, out.as_bytes())
    }))
    .unwrap_or(-99)
}

/// Writes JSON metadata (`count`, `volumes`, `trigrams`, `memoryBytes`, `lastError`) into `out_buf`.
#[no_mangle]
pub extern "C" fn fancun_engine_stats(
    engine: *mut Engine,
    out_buf: *mut u8,
    out_cap: usize,
) -> i64 {
    if engine.is_null() {
        return -1;
    }
    catch_unwind(AssertUnwindSafe(|| {
        let eng = unsafe { &*engine };
        let Ok(guard) = eng.state.read() else {
            return -2;
        };
        let idx = &guard.index;
        let mut vols_json = String::from("[");
        for (i, v) in idx.volumes.iter().enumerate() {
            if i > 0 {
                vols_json.push(',');
            }
            vols_json.push('"');
            escape_json_into(v, &mut vols_json);
            vols_json.push('"');
        }
        vols_json.push(']');

        let mut err_escaped = String::new();
        escape_json_into(&guard.last_error, &mut err_escaped);

        let payload = format!(
            "{{\"count\":{},\"volumes\":{},\"trigrams\":{},\"memoryBytes\":{},\"lastError\":\"{}\"}}",
            idx.count(),
            vols_json,
            idx.tri_keys.len(),
            idx.memory_bytes(),
            err_escaped
        );
        let bytes = payload.as_bytes();
        if out_buf.is_null() || out_cap < bytes.len() {
            return 0;
        }
        unsafe {
            std::ptr::copy_nonoverlapping(bytes.as_ptr(), out_buf, bytes.len());
        }
        bytes.len() as i64
    }))
    .unwrap_or(-99)
}

fn escape_json_into(s: &str, out: &mut String) {
    for ch in s.chars() {
        match ch {
            '\\' => out.push_str("\\\\"),
            '"' => out.push_str("\\\""),
            '\n' => out.push_str("\\n"),
            '\r' => out.push_str("\\r"),
            '\t' => out.push_str("\\t"),
            c if (c as u32) < 0x20 => {}
            c => out.push(c),
        }
    }
}

use std::fs;
use std::panic::{catch_unwind, AssertUnwindSafe};
use std::path::{Path, PathBuf};
use std::slice;
use std::sync::RwLock;
use std::time::{Instant, SystemTime};

use crate::codec::{
    apply_delta_file, current_pointer_path, delta_path_for_snapshot, load_index_smart,
    resolve_active_snapshot,
};
use crate::index::ArenaIndex;
use crate::ntfs_windows::{build_ntfs_index, build_ntfs_to_disk_only};

struct EngineState {
    index: ArenaIndex,
    base_path: Option<PathBuf>,
    snapshot_path: Option<PathBuf>,
    delta_path: Option<PathBuf>,
    delta_offset: u64,
    pointer_sig: Option<(SystemTime, u64)>,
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
                base_path: None,
                snapshot_path: None,
                delta_path: None,
                delta_offset: 0,
                pointer_sig: None,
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

/// Loads (zero-copy `mmap`s) the active `FCIDX002` snapshot (upgrading `.tsv` if needed)
/// and replays any existing `.delta` log. Returns entry count, or < 0 on error.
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
        let base_path = PathBuf::from(path_str.trim());
        match load_index_smart(&base_path) {
            Ok((mut idx, snap_path)) => {
                let delta_path = delta_path_for_snapshot(&snap_path);
                let delta_offset = apply_delta_file(&mut idx, &delta_path, 0);
                let count = idx.count() as i64;
                let ptr_sig = file_sig(&current_pointer_path(&base_path));
                let eng = unsafe { &*engine };
                if let Ok(mut guard) = eng.state.write() {
                    guard.index = idx;
                    guard.base_path = Some(base_path);
                    guard.snapshot_path = Some(snap_path);
                    guard.delta_path = Some(delta_path);
                    guard.delta_offset = delta_offset;
                    guard.pointer_sig = ptr_sig;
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

/// Throttled (1.5s) check for either a new published snapshot (`file-index.current`)
/// OR new incremental `+`/`-` entries appended to `<snapshot>.delta`.
#[no_mangle]
pub extern "C" fn fancun_engine_sync(engine: *mut Engine) -> i64 {
    if engine.is_null() {
        return -1;
    }
    catch_unwind(AssertUnwindSafe(|| {
        let eng = unsafe { &*engine };
        let (base_opt, snap_opt, delta_opt, delta_off, prev_ptr_sig, count, need_check) = {
            let Ok(guard) = eng.state.read() else {
                return -2;
            };
            let need = guard
                .last_stat_check
                .map(|t| t.elapsed().as_millis() >= 1500)
                .unwrap_or(true);
            (
                guard.base_path.clone(),
                guard.snapshot_path.clone(),
                guard.delta_path.clone(),
                guard.delta_offset,
                guard.pointer_sig,
                guard.index.count() as i64,
                need,
            )
        };
        if !need_check {
            return count;
        }
        let Some(base_path) = base_opt else {
            return count;
        };

        // 1. Check if `file-index.current` points to a newer snapshot
        let ptr_path = current_pointer_path(&base_path);
        let cur_ptr_sig = file_sig(&ptr_path);
        let pointer_changed = cur_ptr_sig.is_some() && cur_ptr_sig != prev_ptr_sig;
        if pointer_changed {
            if let Some(next_snap) = resolve_active_snapshot(&base_path) {
                if snap_opt.as_ref() != Some(&next_snap) {
                    if let Ok((mut new_idx, loaded_snap)) = load_index_smart(&base_path) {
                        let new_delta = delta_path_for_snapshot(&loaded_snap);
                        let new_off = apply_delta_file(&mut new_idx, &new_delta, 0);
                        let new_count = new_idx.count() as i64;
                        if let Ok(mut guard) = eng.state.write() {
                            guard.index = new_idx;
                            guard.snapshot_path = Some(loaded_snap);
                            guard.delta_path = Some(new_delta);
                            guard.delta_offset = new_off;
                            guard.pointer_sig = cur_ptr_sig;
                            guard.last_stat_check = Some(Instant::now());
                            guard.last_error.clear();
                        }
                        return new_count;
                    }
                }
            }
        }

        // 2. Check if companion `.delta` grew
        if let Some(delta_path) = delta_opt {
            if let Ok(meta) = fs::metadata(&delta_path) {
                if meta.len() > delta_off {
                    if let Ok(mut guard) = eng.state.write() {
                        let cur_off = guard.delta_offset;
                        let next_off = apply_delta_file(&mut guard.index, &delta_path, cur_off);
                        guard.delta_offset = next_off;
                        guard.pointer_sig = cur_ptr_sig;
                        guard.last_stat_check = Some(Instant::now());
                        return guard.index.count() as i64;
                    }
                }
            }
        }

        if let Ok(mut guard) = eng.state.write() {
            guard.pointer_sig = cur_ptr_sig;
            guard.last_stat_check = Some(Instant::now());
        }
        count
    }))
    .unwrap_or(-99)
}

/// Builds NTFS index, publishes versioned `FCIDX002` + `.current`, and maps it into `engine`.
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
        let base_path = PathBuf::from(out_str.trim());
        match build_ntfs_index(&base_path, filter_str) {
            Ok((idx, snap_path)) => {
                let count = idx.count() as i64;
                let delta_path = delta_path_for_snapshot(&snap_path);
                let ptr_sig = file_sig(&current_pointer_path(&base_path));
                let eng = unsafe { &*engine };
                if let Ok(mut guard) = eng.state.write() {
                    guard.index = idx;
                    guard.base_path = Some(base_path);
                    guard.snapshot_path = Some(snap_path);
                    guard.delta_path = Some(delta_path);
                    guard.delta_offset = 0;
                    guard.pointer_sig = ptr_sig;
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

/// Builds NTFS index and publishes `FCIDX002` + `.current` to disk, then IMMEDIATELY frees
/// all index memory (zero resident RAM for `Fancun.Service`!).
/// Writes JSON summary `{"count":N,"volumes":[...],"snapshot":"..."}` into `out_buf`.
#[no_mangle]
pub extern "C" fn fancun_build_ntfs_disk_only(
    out_path_ptr: *const u8,
    out_path_len: usize,
    filter_ptr: *const u8,
    filter_len: usize,
    out_buf: *mut u8,
    out_cap: usize,
) -> i64 {
    catch_unwind(AssertUnwindSafe(|| {
        let Some(out_str) = read_utf8(out_path_ptr, out_path_len) else {
            return -2;
        };
        let filter_str = read_utf8(filter_ptr, filter_len).unwrap_or("");
        let base_path = PathBuf::from(out_str.trim());
        match build_ntfs_to_disk_only(&base_path, filter_str) {
            Ok(summary) => {
                let mut vols_json = String::from("[");
                for (i, v) in summary.volumes.iter().enumerate() {
                    if i > 0 {
                        vols_json.push(',');
                    }
                    vols_json.push('"');
                    escape_json_into(v, &mut vols_json);
                    vols_json.push('"');
                }
                vols_json.push(']');
                let mut snap_esc = String::new();
                escape_json_into(&summary.snapshot_path.to_string_lossy(), &mut snap_esc);
                let payload = format!(
                    "{{\"count\":{},\"volumes\":{},\"snapshot\":\"{}\"}}",
                    summary.count, vols_json, snap_esc
                );
                let bytes = payload.as_bytes();
                if !out_buf.is_null() && out_cap >= bytes.len() {
                    unsafe {
                        std::ptr::copy_nonoverlapping(bytes.as_ptr(), out_buf, bytes.len());
                    }
                }
                summary.count as i64
            }
            Err(_) => -3,
        }
    }))
    .unwrap_or(-99)
}

/// Appends newline-delimited `is_dir\tpath\n` entries (or `+\tis_dir\tpath\n` / `-\tpath\n`) to the live index.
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
        let mut adds: Vec<(bool, &str)> = Vec::new();
        let mut dels: Vec<&str> = Vec::new();
        for line in text.lines() {
            if let Some(rest) = line.strip_prefix("+\t") {
                if let Some((flag, path)) = rest.split_once('\t') {
                    adds.push((flag == "1", path));
                }
            } else if let Some(path) = line.strip_prefix("-\t") {
                dels.push(path);
            } else if let Some((flag, path)) = line.split_once('\t') {
                adds.push((flag == "1", path));
            }
        }
        if adds.is_empty() && dels.is_empty() {
            return 0;
        }
        let eng = unsafe { &*engine };
        let Ok(mut guard) = eng.state.write() else {
            return -3;
        };
        let mut changed = 0usize;
        if !dels.is_empty() {
            changed += guard.index.remove_paths(&dels);
        }
        if !adds.is_empty() {
            changed += guard.index.append_entries(&adds);
        }
        changed as i64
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

/// Writes JSON metadata (`count`, `volumes`, `trigrams`, `memoryBytes`, `mapped`, `lastError`) into `out_buf`.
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
            "{{\"count\":{},\"volumes\":{},\"trigrams\":{},\"memoryBytes\":{},\"mapped\":{},\"lastError\":\"{}\"}}",
            idx.count(),
            vols_json,
            idx.tri_keys().len(),
            idx.private_memory_bytes(),
            idx.is_mapped(),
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

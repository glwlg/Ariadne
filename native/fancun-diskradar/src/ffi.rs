//! C ABI exports for `fancun_diskradar.dll`.
//!
//! Exports:
//! - `fancun_diskradar_scan(root_utf8, root_len, max_depth, progress_cb, out_json, out_len) -> i32`
//! - `fancun_diskradar_scan_stream(root_utf8, root_len, max_depth, progress_cb, snapshot_cb, out_json, out_len) -> i32`
//! - `fancun_diskradar_cancel()`
//! - `fancun_diskradar_free(ptr, len)`

use std::panic::{catch_unwind, AssertUnwindSafe};
use std::slice;
use std::sync::atomic::{AtomicBool, Ordering};

use crate::model::{serialize_scan_result_json, ScanResult, SnapshotFn};
use crate::ntfs_mft_windows::try_scan_ntfs_mft;
use crate::scanner_parallel::scan_parallel;

static CANCEL_FLAG: AtomicBool = AtomicBool::new(false);

pub type ProgressCallback = extern "system" fn(u64, u64, u64);
pub type SnapshotCallback = extern "system" fn(*const u8, usize);

/// High-level Rust scan entry point: attempts ultra-fast NTFS MFT mode first on Windows
/// drive roots, and transparently falls back to parallel Win32 metadata scanning.
pub fn scan_path(
    root: &str,
    max_depth: u32,
    progress_cb: Option<ProgressCallback>,
) -> Result<ScanResult, std::io::Error> {
    scan_path_streaming(root, max_depth, progress_cb, None)
}

/// High-level Rust scan entry point with optional live partial tree snapshot streaming.
pub fn scan_path_streaming(
    root: &str,
    max_depth: u32,
    progress_cb: Option<ProgressCallback>,
    snapshot_cb: Option<SnapshotCallback>,
) -> Result<ScanResult, std::io::Error> {
    CANCEL_FLAG.store(false, Ordering::SeqCst);

    let report = |files: u64, dirs: u64, bytes: u64| {
        if let Some(cb) = progress_cb {
            cb(files, dirs, bytes);
        }
    };

    let emit_snap = |res: &ScanResult| {
        if let Some(cb) = snapshot_cb {
            let json = serialize_scan_result_json(res);
            let bytes = json.as_bytes();
            if !bytes.is_empty() {
                cb(bytes.as_ptr(), bytes.len());
            }
        }
    };
    let snap_opt: Option<SnapshotFn<'_>> = if snapshot_cb.is_some() {
        Some(&emit_snap)
    } else {
        None
    };

    match try_scan_ntfs_mft(root, max_depth, &CANCEL_FLAG, &report, snap_opt) {
        Ok(res) => Ok(res),
        Err(e) if e.kind() == std::io::ErrorKind::Interrupted => Err(e),
        Err(_) => scan_parallel(root, max_depth, &CANCEL_FLAG, &report, snap_opt),
    }
}

/// Scans `root_utf8` (length `root_len`) and writes a freshly allocated UTF-8 JSON buffer
/// into `*out_json` / `*out_len`. Caller MUST free the buffer using `fancun_diskradar_free`.
///
/// Return codes:
/// - `0`: success
/// - `1`: cancelled via `fancun_diskradar_cancel`
/// - `-1`: invalid arguments
/// - `-2`: scan error
/// - `-99`: internal panic caught
#[no_mangle]
pub extern "C" fn fancun_diskradar_scan(
    root_utf8: *const u8,
    root_len: usize,
    max_depth: u32,
    progress_cb: Option<ProgressCallback>,
    out_json: *mut *mut u8,
    out_len: *mut usize,
) -> i32 {
    fancun_diskradar_scan_stream(
        root_utf8,
        root_len,
        max_depth,
        progress_cb,
        None,
        out_json,
        out_len,
    )
}

/// Streaming variant of `fancun_diskradar_scan`: periodically invokes `snapshot_cb(json_ptr, json_len)`
/// with compact partial tree JSON while scanning so callers can render the Treemap progressively.
#[no_mangle]
pub extern "C" fn fancun_diskradar_scan_stream(
    root_utf8: *const u8,
    root_len: usize,
    max_depth: u32,
    progress_cb: Option<ProgressCallback>,
    snapshot_cb: Option<SnapshotCallback>,
    out_json: *mut *mut u8,
    out_len: *mut usize,
) -> i32 {
    if root_utf8.is_null() || root_len == 0 || out_json.is_null() || out_len.is_null() {
        return -1;
    }

    catch_unwind(AssertUnwindSafe(|| {
        unsafe {
            *out_json = std::ptr::null_mut();
            *out_len = 0;
        }
        let bytes = unsafe { slice::from_raw_parts(root_utf8, root_len) };
        let Ok(root_str) = std::str::from_utf8(bytes) else {
            return -1;
        };
        let trimmed = root_str.trim();
        if trimmed.is_empty() {
            return -1;
        }

        match scan_path_streaming(trimmed, max_depth, progress_cb, snapshot_cb) {
            Ok(result) => {
                let json = serialize_scan_result_json(&result);
                let boxed = json.into_bytes().into_boxed_slice();
                let len = boxed.len();
                let raw = Box::into_raw(boxed) as *mut u8;
                unsafe {
                    *out_json = raw;
                    *out_len = len;
                }
                0
            }
            Err(e) if e.kind() == std::io::ErrorKind::Interrupted => 1,
            Err(_) => -2,
        }
    }))
    .unwrap_or(-99)
}

/// Signals any active scan to abort cleanly as soon as possible.
#[no_mangle]
pub extern "C" fn fancun_diskradar_cancel() {
    CANCEL_FLAG.store(true, Ordering::SeqCst);
}

/// Frees a JSON buffer previously returned by `fancun_diskradar_scan` or `fancun_diskradar_scan_stream`.
#[no_mangle]
pub extern "C" fn fancun_diskradar_free(ptr: *mut u8, len: usize) {
    if ptr.is_null() || len == 0 {
        return;
    }
    let _ = catch_unwind(AssertUnwindSafe(|| unsafe {
        let slice_ptr = std::ptr::slice_from_raw_parts_mut(ptr, len);
        drop(Box::from_raw(slice_ptr));
    }));
}

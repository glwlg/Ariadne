//! Multi-threaded directory metadata scanner.
//!
//! - On Windows: uses `FindFirstFileExW(..., FindExInfoBasic, ..., FIND_FIRST_EX_LARGE_FETCH)`
//!   across a parallel worker pool (up to 16 threads). NEVER calls `CreateFileW` / `ReadFile`
//!   on cloud placeholders. Queries `GetCompressedFileSizeW` only on non-cloud sparse,
//!   compressed, or virtual-disk files.
//! - On non-Windows (Linux/macOS): parallel `std::fs::read_dir` + `symlink_metadata` so unit
//!   tests and FFI integration tests work seamlessly on Linux CI.

use std::sync::atomic::AtomicBool;

use crate::model::{ScanResult, SnapshotFn};
use crate::ntfs_mft_windows::ProgressFn;

#[cfg(windows)]
mod impl_os {
    use std::collections::VecDeque;
    use std::ffi::c_void;
    use std::io;
    use std::sync::atomic::{AtomicBool, AtomicU64, Ordering};
    use std::sync::{Arc, Condvar, Mutex};
    use std::thread;
    use std::time::Instant;

    use crate::classifier::{
        is_cloud_only_attributes, is_sparse_file, should_query_compressed_size,
        FILE_ATTRIBUTE_DIRECTORY, FILE_ATTRIBUTE_REPARSE_POINT,
    };
    use crate::model::{
        finalize_partial_snapshot, finalize_scan, ScanResult, SnapshotFn, TreeNode,
    };
    use crate::ntfs_mft_windows::ProgressFn;

    const FIND_EX_INFO_BASIC: u32 = 1;
    const FIND_EX_SEARCH_NAME_MATCH: u32 = 0;
    const FIND_FIRST_EX_LARGE_FETCH: u32 = 2;
    const INVALID_HANDLE_VALUE: *mut c_void = (-1isize) as *mut c_void;
    const INVALID_FILE_SIZE: u32 = 0xFFFF_FFFF;
    const NO_ERROR: u32 = 0;

    #[repr(C)]
    #[derive(Clone, Copy)]
    struct FileTime {
        dw_low_date_time: u32,
        dw_high_date_time: u32,
    }

    #[repr(C)]
    struct Win32FindDataW {
        dw_file_attributes: u32,
        ft_creation_time: FileTime,
        ft_last_access_time: FileTime,
        ft_last_write_time: FileTime,
        n_file_size_high: u32,
        n_file_size_low: u32,
        dw_reserved0: u32,
        dw_reserved1: u32,
        c_file_name: [u16; 260],
        c_alternate_file_name: [u16; 14],
    }

    #[link(name = "kernel32")]
    extern "system" {
        fn FindFirstFileExW(
            lpFileName: *const u16,
            fInfoLevelId: u32,
            lpFindFileData: *mut Win32FindDataW,
            fSearchOp: u32,
            lpSearchFilter: *mut c_void,
            dwAdditionalFlags: u32,
        ) -> *mut c_void;
        fn FindNextFileW(hFindFile: *mut c_void, lpFindFileData: *mut Win32FindDataW) -> i32;
        fn FindClose(hFindFile: *mut c_void) -> i32;
        fn GetCompressedFileSizeW(lpFileName: *const u16, lpFileSizeHigh: *mut u32) -> u32;
        fn GetLastError() -> u32;
    }

    fn utf16_z_long_path(path: &str) -> Vec<u16> {
        let mut s = if path.starts_with(r"\\?\") {
            path.to_string()
        } else if let Some(unc) = path.strip_prefix(r"\\") {
            format!(r"\\?\UNC\{}", unc)
        } else {
            format!(r"\\?\{}", path)
        };
        if s.contains('/') {
            s = s.replace('/', "\\");
        }
        let mut v: Vec<u16> = s.encode_utf16().collect();
        v.push(0);
        v
    }

    fn query_compressed_size(path: &str, fallback_logical: u64) -> u64 {
        let w = utf16_z_long_path(path);
        let mut high: u32 = 0;
        let low = unsafe { GetCompressedFileSizeW(w.as_ptr(), &mut high) };
        if low == INVALID_FILE_SIZE {
            let err = unsafe { GetLastError() };
            if err != NO_ERROR {
                return fallback_logical;
            }
        }
        ((high as u64) << 32) | (low as u64)
    }

    struct RawDirRecord {
        parent_idx: Option<usize>,
        name: String,
        path: String,
        files: Vec<TreeNode>,
        child_dirs: Vec<usize>,
    }

    /// Compact shallow live tree (depth <= 3) updated in O(1) by workers for
    /// lock-light progressive Treemap rendering during active scans.
    const LIVE_MAX_DEPTH: u32 = 3;
    const LIVE_MAX_FILES_PER_DIR: usize = 24;

    struct LiveDirNode {
        name: String,
        path: String,
        direct_phys: u64,
        direct_logi: u64,
        direct_files: u64,
        direct_dirs: u64,
        top_files: Vec<TreeNode>,
        child_live_dirs: Vec<usize>,
    }

    struct WorkState {
        // (raw_dir_idx, live_bucket_idx, dir_path, depth)
        queue: VecDeque<(usize, usize, String, u32)>,
        active_workers: usize,
    }

    fn build_live_tree_node(live: &[LiveDirNode], idx: usize) -> TreeNode {
        let rec = &live[idx];
        let mut node = TreeNode::new_dir(rec.name.clone(), rec.path.clone());
        let mut phys = rec.direct_phys;
        let mut logi = rec.direct_logi;
        let mut files = rec.direct_files;
        let mut dirs = rec.direct_dirs;

        for f in &rec.top_files {
            node.children.push(f.clone());
        }

        for &cidx in &rec.child_live_dirs {
            let child = build_live_tree_node(live, cidx);
            if child.physical_bytes > 0 || child.logical_bytes > 0 || child.file_count > 0 {
                phys = phys.saturating_add(child.physical_bytes);
                logi = logi.saturating_add(child.logical_bytes);
                files = files.saturating_add(child.file_count);
                dirs = dirs.saturating_add(child.dir_count).saturating_add(1);
                node.children.push(child);
            }
        }

        node.physical_bytes = phys;
        node.logical_bytes = logi;
        node.file_count = files;
        node.dir_count = dirs;
        node
    }

    pub fn scan_parallel(
        root: &str,
        max_depth: u32,
        cancel: &AtomicBool,
        progress: ProgressFn<'_>,
        snapshot: Option<SnapshotFn<'_>>,
    ) -> Result<ScanResult, io::Error> {
        let started = Instant::now();
        let clean_root = normalize_root_display(root);
        let root_name = root_display_name(&clean_root);

        let dirs = Arc::new(Mutex::new(vec![RawDirRecord {
            parent_idx: None,
            name: root_name.clone(),
            path: clean_root.clone(),
            files: Vec::new(),
            child_dirs: Vec::new(),
        }]));

        let live_nodes = Arc::new(Mutex::new(vec![LiveDirNode {
            name: root_name,
            path: clean_root.clone(),
            direct_phys: 0,
            direct_logi: 0,
            direct_files: 0,
            direct_dirs: 0,
            top_files: Vec::new(),
            child_live_dirs: Vec::new(),
        }]));

        let state = Arc::new((
            Mutex::new(WorkState {
                queue: VecDeque::from([(0usize, 0usize, clean_root.clone(), 0u32)]),
                active_workers: 0,
            }),
            Condvar::new(),
        ));

        let files_cnt = Arc::new(AtomicU64::new(0));
        let dirs_cnt = Arc::new(AtomicU64::new(1));
        let bytes_cnt = Arc::new(AtomicU64::new(0));

        let num_threads = thread::available_parallelism()
            .map(|n| n.get())
            .unwrap_or(4)
            .clamp(2, 16);

        let done_flag = Arc::new(AtomicBool::new(false));
        let enable_live = snapshot.is_some();
        let mut handles = Vec::with_capacity(num_threads);

        for _ in 0..num_threads {
            let dirs = Arc::clone(&dirs);
            let live_nodes = Arc::clone(&live_nodes);
            let state = Arc::clone(&state);
            let files_cnt = Arc::clone(&files_cnt);
            let dirs_cnt = Arc::clone(&dirs_cnt);
            let bytes_cnt = Arc::clone(&bytes_cnt);
            let cancel_ptr = cancel as *const AtomicBool as usize;

            handles.push(thread::spawn(move || {
                // SAFETY: `cancel` lives for the entire duration of `scan_parallel` and we join all threads before returning.
                let cancel_ref = unsafe { &*(cancel_ptr as *const AtomicBool) };
                let (lock, cvar) = &*state;

                loop {
                    let task = {
                        let mut st = lock.lock().unwrap();
                        loop {
                            if cancel_ref.load(Ordering::Relaxed) {
                                st.queue.clear();
                                cvar.notify_all();
                                return;
                            }
                            if let Some(item) = st.queue.pop_front() {
                                st.active_workers += 1;
                                break Some(item);
                            }
                            if st.active_workers == 0 {
                                cvar.notify_all();
                                break None;
                            }
                            st = cvar.wait(st).unwrap();
                        }
                    };

                    let Some((dir_idx, live_idx, dir_path, depth)) = task else {
                        return;
                    };

                    if !cancel_ref.load(Ordering::Relaxed) && depth <= 128 {
                        let (files, subdirs) = scan_single_dir_win32(
                            &dir_path,
                            cancel_ref,
                            &files_cnt,
                            &bytes_cnt,
                        );

                        let mut dir_phys = 0u64;
                        let mut dir_logi = 0u64;
                        let dir_file_count = files.len() as u64;
                        let mut live_top_files: Vec<TreeNode> = Vec::new();
                        if enable_live {
                            for f in &files {
                                dir_phys = dir_phys.saturating_add(f.physical_bytes);
                                dir_logi = dir_logi.saturating_add(f.logical_bytes);
                            }
                            if depth < LIVE_MAX_DEPTH && !files.is_empty() {
                                let mut ranked: Vec<&TreeNode> = files
                                    .iter()
                                    .filter(|f| f.physical_bytes > 0)
                                    .collect();
                                ranked.sort_by(|a, b| b.physical_bytes.cmp(&a.physical_bytes));
                                for f in ranked.into_iter().take(LIVE_MAX_FILES_PER_DIR) {
                                    live_top_files.push(f.clone());
                                }
                            }
                        }

                        let mut child_live_indices: Vec<usize> = Vec::with_capacity(subdirs.len());
                        if enable_live {
                            let mut lguard = live_nodes.lock().unwrap();
                            lguard[live_idx].direct_phys =
                                lguard[live_idx].direct_phys.saturating_add(dir_phys);
                            lguard[live_idx].direct_logi =
                                lguard[live_idx].direct_logi.saturating_add(dir_logi);
                            lguard[live_idx].direct_files =
                                lguard[live_idx].direct_files.saturating_add(dir_file_count);
                            if depth < LIVE_MAX_DEPTH {
                                lguard[live_idx].top_files = live_top_files;
                                for (sub_name, sub_path) in &subdirs {
                                    let lidx = lguard.len();
                                    lguard.push(LiveDirNode {
                                        name: sub_name.clone(),
                                        path: sub_path.clone(),
                                        direct_phys: 0,
                                        direct_logi: 0,
                                        direct_files: 0,
                                        direct_dirs: 0,
                                        top_files: Vec::new(),
                                        child_live_dirs: Vec::new(),
                                    });
                                    child_live_indices.push(lidx);
                                }
                                lguard[live_idx]
                                    .child_live_dirs
                                    .extend_from_slice(&child_live_indices);
                            } else {
                                lguard[live_idx].direct_dirs = lguard[live_idx]
                                    .direct_dirs
                                    .saturating_add(subdirs.len() as u64);
                                child_live_indices.resize(subdirs.len(), live_idx);
                            }
                        } else {
                            child_live_indices.resize(subdirs.len(), 0);
                        }

                        let mut new_tasks = Vec::with_capacity(subdirs.len());
                        {
                            let mut dguard = dirs.lock().unwrap();
                            dguard[dir_idx].files = files;
                            let mut child_indices = Vec::with_capacity(subdirs.len());
                            for ((sub_name, sub_path), sub_live_idx) in
                                subdirs.into_iter().zip(child_live_indices.into_iter())
                            {
                                let idx = dguard.len();
                                dguard.push(RawDirRecord {
                                    parent_idx: Some(dir_idx),
                                    name: sub_name,
                                    path: sub_path.clone(),
                                    files: Vec::new(),
                                    child_dirs: Vec::new(),
                                });
                                child_indices.push(idx);
                                new_tasks.push((idx, sub_live_idx, sub_path, depth + 1));
                            }
                            dguard[dir_idx].child_dirs = child_indices;
                        }
                        if !new_tasks.is_empty() {
                            dirs_cnt.fetch_add(new_tasks.len() as u64, Ordering::Relaxed);
                            let mut st = lock.lock().unwrap();
                            for t in new_tasks {
                                st.queue.push_back(t);
                            }
                            cvar.notify_all();
                        }
                    }

                    let mut st = lock.lock().unwrap();
                    st.active_workers -= 1;
                    if st.queue.is_empty() && st.active_workers == 0 {
                        cvar.notify_all();
                    }
                }
            }));
        }

        // Progress & live Treemap snapshot reporter loop on caller thread until workers finish
        let (lock, cvar) = &*state;
        let mut last_snapshot = Instant::now();
        let mut last_snap_bytes = 0u64;
        loop {
            thread::sleep(std::time::Duration::from_millis(80));
            let cur_files = files_cnt.load(Ordering::Relaxed);
            let cur_dirs = dirs_cnt.load(Ordering::Relaxed);
            let cur_bytes = bytes_cnt.load(Ordering::Relaxed);
            progress(cur_files, cur_dirs, cur_bytes);

            if let Some(snap_cb) = snapshot {
                if !cancel.load(Ordering::Relaxed)
                    && cur_bytes > 0
                    && cur_bytes != last_snap_bytes
                    && last_snapshot.elapsed().as_millis() >= 200
                {
                    let partial_tree = {
                        let lguard = live_nodes.lock().unwrap();
                        build_live_tree_node(&lguard, 0)
                    };
                    if partial_tree.physical_bytes > 0 {
                        let partial_res = finalize_partial_snapshot(
                            partial_tree,
                            clean_root.clone(),
                            "parallel_win32",
                            started.elapsed().as_millis() as u64,
                            LIVE_MAX_DEPTH,
                            Some(cur_files),
                            Some(cur_dirs),
                        );
                        snap_cb(&partial_res);
                        last_snap_bytes = cur_bytes;
                        last_snapshot = Instant::now();
                    }
                }
            }

            let st = lock.lock().unwrap();
            if (st.queue.is_empty() && st.active_workers == 0) || cancel.load(Ordering::Relaxed) {
                drop(st);
                cvar.notify_all();
                break;
            }
        }
        done_flag.store(true, Ordering::Relaxed);

        for h in handles {
            let _ = h.join();
        }

        if cancel.load(Ordering::Relaxed) {
            return Err(io::Error::new(io::ErrorKind::Interrupted, "scan cancelled"));
        }

        let mut raw_dirs = Arc::try_unwrap(dirs)
            .map_err(|_| io::Error::new(io::ErrorKind::Other, "dirs lock still held"))?
            .into_inner()
            .unwrap();

        let root_tree = assemble_tree(&mut raw_dirs, 0);
        progress(
            files_cnt.load(Ordering::Relaxed),
            dirs_cnt.load(Ordering::Relaxed),
            bytes_cnt.load(Ordering::Relaxed),
        );
        let elapsed_ms = started.elapsed().as_millis() as u64;
        Ok(finalize_scan(
            root_tree,
            clean_root,
            "parallel_win32",
            elapsed_ms,
            max_depth,
        ))
    }

    fn scan_single_dir_win32(
        dir_path: &str,
        cancel: &AtomicBool,
        files_cnt: &AtomicU64,
        bytes_cnt: &AtomicU64,
    ) -> (Vec<TreeNode>, Vec<(String, String)>) {
        let base_trim = dir_path.trim_end_matches('\\');
        let pattern = format!("{}\\*", base_trim);
        let pattern_w = utf16_z_long_path(&pattern);

        let mut data: Win32FindDataW = unsafe { std::mem::zeroed() };
        let handle = unsafe {
            FindFirstFileExW(
                pattern_w.as_ptr(),
                FIND_EX_INFO_BASIC,
                &mut data,
                FIND_EX_SEARCH_NAME_MATCH,
                std::ptr::null_mut(),
                FIND_FIRST_EX_LARGE_FETCH,
            )
        };
        if handle == INVALID_HANDLE_VALUE || handle.is_null() {
            return (Vec::new(), Vec::new());
        }

        struct FindGuard(*mut c_void);
        impl Drop for FindGuard {
            fn drop(&mut self) {
                unsafe {
                    FindClose(self.0);
                }
            }
        }
        let _guard = FindGuard(handle);

        let mut files = Vec::new();
        let mut subdirs = Vec::new();
        let mut local_files = 0u64;
        let mut local_bytes = 0u64;

        loop {
            if cancel.load(Ordering::Relaxed) {
                break;
            }
            let name_len = data
                .c_file_name
                .iter()
                .position(|&c| c == 0)
                .unwrap_or(data.c_file_name.len());
            let name = String::from_utf16_lossy(&data.c_file_name[..name_len]);

            if name != "." && name != ".." && !name.is_empty() {
                let attrs = data.dw_file_attributes;
                let is_dir = (attrs & FILE_ATTRIBUTE_DIRECTORY) != 0;
                let is_reparse = (attrs & FILE_ATTRIBUTE_REPARSE_POINT) != 0;
                let reparse_tag = if is_reparse { data.dw_reserved0 } else { 0 };
                let child_path = format!("{}\\{}", base_trim, name);

                if is_dir {
                    // Never recurse into directory reparse points / junctions / symlinks
                    if !is_reparse {
                        subdirs.push((name, child_path));
                    }
                } else {
                    let logical = ((data.n_file_size_high as u64) << 32)
                        | (data.n_file_size_low as u64);
                    let cloud_only = is_cloud_only_attributes(attrs, reparse_tag);
                    let physical = if cloud_only {
                        0
                    } else if should_query_compressed_size(attrs, &name) {
                        query_compressed_size(&child_path, logical)
                    } else {
                        logical
                    };
                    let sparse = is_sparse_file(attrs, logical, physical, cloud_only);
                    files.push(TreeNode::new_file(
                        name,
                        child_path,
                        physical,
                        logical,
                        cloud_only,
                        sparse,
                    ));
                    local_files += 1;
                    local_bytes = local_bytes.saturating_add(physical);
                }
            }

            let next_ok = unsafe { FindNextFileW(handle, &mut data) };
            if next_ok == 0 {
                break;
            }
        }

        if local_files > 0 {
            files_cnt.fetch_add(local_files, Ordering::Relaxed);
        }
        if local_bytes > 0 {
            bytes_cnt.fetch_add(local_bytes, Ordering::Relaxed);
        }

        (files, subdirs)
    }

    fn assemble_tree(raw: &mut [RawDirRecord], idx: usize) -> TreeNode {
        let name = std::mem::take(&mut raw[idx].name);
        let path = std::mem::take(&mut raw[idx].path);
        let mut node = TreeNode::new_dir(name, path);
        let mut children = std::mem::take(&mut raw[idx].files);
        let sub_indices = std::mem::take(&mut raw[idx].child_dirs);
        children.reserve(sub_indices.len());
        for cidx in sub_indices {
            children.push(assemble_tree(raw, cidx));
        }
        let _ = raw[idx].parent_idx;
        node.children = children;
        node
    }

    fn normalize_root_display(root: &str) -> String {
        let mut s = root.trim().replace('/', "\\");
        while s.len() > 3 && s.ends_with('\\') {
            s.pop();
        }
        if s.len() == 2 && s.as_bytes()[1] == b':' {
            s.push('\\');
        }
        s
    }

    fn root_display_name(root: &str) -> String {
        if root.len() == 3 && root.as_bytes()[1] == b':' && root.as_bytes()[2] == b'\\' {
            return root.to_string();
        }
        root.rsplit('\\')
            .find(|s| !s.is_empty())
            .unwrap_or(root)
            .to_string()
    }
}

#[cfg(not(windows))]
mod impl_os {
    use std::fs;
    use std::io;
    use std::path::Path;
    use std::sync::atomic::{AtomicBool, AtomicU64, Ordering};
    use std::time::Instant;

    use crate::model::{
        finalize_partial_snapshot, finalize_scan, ScanResult, SnapshotFn, TreeNode,
    };
    use crate::ntfs_mft_windows::ProgressFn;

    #[cfg(unix)]
    use std::os::unix::fs::MetadataExt;

    pub fn scan_parallel(
        root: &str,
        max_depth: u32,
        cancel: &AtomicBool,
        progress: ProgressFn<'_>,
        snapshot: Option<SnapshotFn<'_>>,
    ) -> Result<ScanResult, io::Error> {
        let started = Instant::now();
        let path = Path::new(root);
        let meta = fs::symlink_metadata(path)?;
        if !meta.is_dir() {
            return Err(io::Error::new(
                io::ErrorKind::InvalidInput,
                "scan root is not a directory",
            ));
        }
        let files_cnt = AtomicU64::new(0);
        let dirs_cnt = AtomicU64::new(1);
        let bytes_cnt = AtomicU64::new(0);

        let root_name = path
            .file_name()
            .map(|n| n.to_string_lossy().into_owned())
            .unwrap_or_else(|| root.to_string());

        let mut root_node = TreeNode::new_dir(root_name, root.to_string());
        if let Ok(entries) = fs::read_dir(path) {
            let mut last_snap = Instant::now();
            for entry in entries.flatten() {
                if cancel.load(Ordering::Relaxed) {
                    return Err(io::Error::new(io::ErrorKind::Interrupted, "scan cancelled"));
                }
                let Ok(meta) = fs::symlink_metadata(entry.path()) else {
                    continue;
                };
                if meta.file_type().is_symlink() {
                    continue;
                }
                let ename = entry.file_name().to_string_lossy().into_owned();
                let epath = entry.path();
                if meta.is_dir() {
                    dirs_cnt.fetch_add(1, Ordering::Relaxed);
                    let child = walk_dir(
                        &epath,
                        ename,
                        1,
                        cancel,
                        &files_cnt,
                        &dirs_cnt,
                        &bytes_cnt,
                    )?;
                    root_node.children.push(child);
                } else {
                    let logical = meta.len();
                    #[cfg(unix)]
                    let physical = {
                        let blocks_bytes = meta.blocks().saturating_mul(512);
                        if blocks_bytes < logical && logical >= 4096 {
                            blocks_bytes
                        } else {
                            logical
                        }
                    };
                    #[cfg(not(unix))]
                    let physical = logical;
                    let sparse = logical > 0 && physical < logical;
                    files_cnt.fetch_add(1, Ordering::Relaxed);
                    bytes_cnt.fetch_add(physical, Ordering::Relaxed);
                    root_node.children.push(TreeNode::new_file(
                        ename,
                        epath.to_string_lossy().into_owned(),
                        physical,
                        logical,
                        false,
                        sparse,
                    ));
                }

                if let Some(snap_cb) = snapshot {
                    if bytes_cnt.load(Ordering::Relaxed) > 0
                        && (last_snap.elapsed().as_millis() >= 150 || root_node.children.len() == 1)
                    {
                        let mut cloned = root_node.clone();
                        rollup_partial_sizes(&mut cloned);
                        let partial = finalize_partial_snapshot(
                            cloned,
                            root.to_string(),
                            "parallel_win32",
                            started.elapsed().as_millis() as u64,
                            3,
                            Some(files_cnt.load(Ordering::Relaxed)),
                            Some(dirs_cnt.load(Ordering::Relaxed)),
                        );
                        snap_cb(&partial);
                        last_snap = Instant::now();
                    }
                }
            }
        }
        progress(
            files_cnt.load(Ordering::Relaxed),
            dirs_cnt.load(Ordering::Relaxed),
            bytes_cnt.load(Ordering::Relaxed),
        );
        let elapsed_ms = started.elapsed().as_millis() as u64;
        Ok(finalize_scan(
            root_node,
            root.to_string(),
            "parallel_win32",
            elapsed_ms,
            max_depth,
        ))
    }

    fn rollup_partial_sizes(node: &mut TreeNode) {
        if !node.is_dir {
            return;
        }
        let mut phys = 0u64;
        let mut logi = 0u64;
        let mut files = 0u64;
        let mut dirs = 0u64;
        for ch in &mut node.children {
            rollup_partial_sizes(ch);
            phys = phys.saturating_add(ch.physical_bytes);
            logi = logi.saturating_add(ch.logical_bytes);
            files = files.saturating_add(ch.file_count);
            dirs = dirs.saturating_add(ch.dir_count);
            if ch.is_dir {
                dirs = dirs.saturating_add(1);
            }
        }
        node.physical_bytes = phys;
        node.logical_bytes = logi;
        node.file_count = files;
        node.dir_count = dirs;
    }

    fn walk_dir(
        path: &Path,
        name: String,
        depth: u32,
        cancel: &AtomicBool,
        files_cnt: &AtomicU64,
        dirs_cnt: &AtomicU64,
        bytes_cnt: &AtomicU64,
    ) -> Result<TreeNode, io::Error> {
        if cancel.load(Ordering::Relaxed) {
            return Err(io::Error::new(io::ErrorKind::Interrupted, "scan cancelled"));
        }
        let mut node = TreeNode::new_dir(name, path.to_string_lossy().into_owned());
        if depth > 128 {
            return Ok(node);
        }
        let Ok(entries) = fs::read_dir(path) else {
            return Ok(node);
        };
        for entry in entries.flatten() {
            if cancel.load(Ordering::Relaxed) {
                return Err(io::Error::new(io::ErrorKind::Interrupted, "scan cancelled"));
            }
            let Ok(meta) = fs::symlink_metadata(entry.path()) else {
                continue;
            };
            if meta.file_type().is_symlink() {
                continue;
            }
            let ename = entry.file_name().to_string_lossy().into_owned();
            let epath = entry.path();
            if meta.is_dir() {
                dirs_cnt.fetch_add(1, Ordering::Relaxed);
                let child = walk_dir(
                    &epath,
                    ename,
                    depth + 1,
                    cancel,
                    files_cnt,
                    dirs_cnt,
                    bytes_cnt,
                )?;
                node.children.push(child);
            } else {
                let logical = meta.len();
                #[cfg(unix)]
                let physical = {
                    let blocks_bytes = meta.blocks().saturating_mul(512);
                    if blocks_bytes < logical && logical >= 4096 {
                        blocks_bytes
                    } else {
                        logical
                    }
                };
                #[cfg(not(unix))]
                let physical = logical;
                let sparse = logical > 0 && physical < logical;
                files_cnt.fetch_add(1, Ordering::Relaxed);
                bytes_cnt.fetch_add(physical, Ordering::Relaxed);
                node.children.push(TreeNode::new_file(
                    ename,
                    epath.to_string_lossy().into_owned(),
                    physical,
                    logical,
                    false,
                    sparse,
                ));
            }
        }
        Ok(node)
    }
}

pub fn scan_parallel(
    root: &str,
    max_depth: u32,
    cancel: &AtomicBool,
    progress: ProgressFn<'_>,
    snapshot: Option<SnapshotFn<'_>>,
) -> Result<ScanResult, std::io::Error> {
    impl_os::scan_parallel(root, max_depth, cancel, progress, snapshot)
}

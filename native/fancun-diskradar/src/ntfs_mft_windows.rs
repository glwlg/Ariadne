//! Ultra-fast NTFS MFT sequential scanner (Windows elevated mode).
//!
//! Opens `\\.\X:`, queries `FSCTL_GET_NTFS_VOLUME_DATA`, decodes `$MFT` record 0 data runs,
//! and streams MFT records in 1 MB sequential chunks with safe USA fixup handling.
//! Automatically falls back cleanly to parallel Win32 metadata scan if elevation is absent,
//! the target is not an NTFS volume root, or `$MFT` uses an unsupported attribute list layout.

use std::sync::atomic::AtomicBool;

use crate::model::{ScanResult, SnapshotFn};

pub type ProgressFn<'a> = &'a dyn Fn(u64, u64, u64);

#[cfg(windows)]
mod win {
    use std::collections::HashMap;
    use std::ffi::c_void;
    use std::io;
    use std::mem::size_of;
    use std::sync::atomic::{AtomicBool, Ordering};
    use std::time::Instant;

    use crate::classifier::{
        is_cloud_only_attributes, is_sparse_file, FILE_ATTRIBUTE_REPARSE_POINT,
    };
    use crate::mft_parse::{apply_usa_fixup, parse_mft_record, ParsedMftRecord, NTFS_ROOT_FRN};
    use crate::model::{
        finalize_partial_snapshot, finalize_scan, ScanResult, SnapshotFn, TreeNode,
    };
    use crate::ntfs_mft_windows::ProgressFn;

    const GENERIC_READ: u32 = 0x8000_0000;
    const FILE_SHARE_READ: u32 = 0x0000_0001;
    const FILE_SHARE_WRITE: u32 = 0x0000_0002;
    const FILE_SHARE_DELETE: u32 = 0x0000_0004;
    const OPEN_EXISTING: u32 = 3;
    const FILE_FLAG_SEQUENTIAL_SCAN: u32 = 0x0800_0000;
    const FILE_BEGIN: u32 = 0;
    const FSCTL_GET_NTFS_VOLUME_DATA: u32 = 0x0009_0064;
    const INVALID_HANDLE_VALUE: *mut c_void = (-1isize) as *mut c_void;

    #[repr(C)]
    #[derive(Default)]
    struct NtfsVolumeDataBuffer {
        volume_serial_number: i64,
        number_sectors: i64,
        total_clusters: i64,
        free_clusters: i64,
        total_reserved: i64,
        bytes_per_sector: u32,
        bytes_per_cluster: u32,
        bytes_per_file_record_segment: u32,
        clusters_per_file_record_segment: u32,
        mft_valid_data_length: i64,
        mft_start_lcn: i64,
        mft2_start_lcn: i64,
        mft_zone_start: i64,
        mft_zone_end: i64,
    }

    #[link(name = "kernel32")]
    extern "system" {
        fn GetVolumeInformationW(
            lpRootPathName: *const u16,
            lpVolumeNameBuffer: *mut u16,
            nVolumeNameSize: u32,
            lpVolumeSerialNumber: *mut u32,
            lpMaximumComponentLength: *mut u32,
            lpFileSystemFlags: *mut u32,
            lpFileSystemNameBuffer: *mut u16,
            nFileSystemNameSize: u32,
        ) -> i32;
        fn CreateFileW(
            lpFileName: *const u16,
            dwDesiredAccess: u32,
            dwShareMode: u32,
            lpSecurityAttributes: *const c_void,
            dwCreationDisposition: u32,
            dwFlagsAndAttributes: u32,
            hTemplateFile: *mut c_void,
        ) -> *mut c_void;
        fn DeviceIoControl(
            hDevice: *mut c_void,
            dwIoControlCode: u32,
            lpInBuffer: *const c_void,
            nInBufferSize: u32,
            lpOutBuffer: *mut c_void,
            nOutBufferSize: u32,
            lpBytesReturned: *mut u32,
            lpOverlapped: *mut c_void,
        ) -> i32;
        fn SetFilePointerEx(
            hFile: *mut c_void,
            liDistanceToMove: i64,
            lpNewFilePointer: *mut i64,
            dwMoveMethod: u32,
        ) -> i32;
        fn ReadFile(
            hFile: *mut c_void,
            lpBuffer: *mut c_void,
            nNumberOfBytesToRead: u32,
            lpNumberOfBytesRead: *mut u32,
            lpOverlapped: *mut c_void,
        ) -> i32;
        fn CloseHandle(hObject: *mut c_void) -> i32;
    }

    struct HandleGuard(*mut c_void);
    impl Drop for HandleGuard {
        fn drop(&mut self) {
            if !self.0.is_null() && self.0 != INVALID_HANDLE_VALUE {
                unsafe {
                    CloseHandle(self.0);
                }
            }
        }
    }

    fn utf16_z(s: &str) -> Vec<u16> {
        let mut v: Vec<u16> = s.encode_utf16().collect();
        v.push(0);
        v
    }

    /// Checks whether `root` is a drive root like `C:\` or `C:` and returns canonical `C:\`.
    fn parse_drive_root(root: &str) -> Option<String> {
        let s = root.trim().replace('/', "\\");
        let b = s.as_bytes();
        if b.len() == 2 && b[0].is_ascii_alphabetic() && b[1] == b':' {
            return Some(format!("{}:\\", (b[0] as char).to_ascii_uppercase()));
        }
        if b.len() == 3 && b[0].is_ascii_alphabetic() && b[1] == b':' && b[2] == b'\\' {
            return Some(format!("{}:\\", (b[0] as char).to_ascii_uppercase()));
        }
        None
    }

    fn is_ntfs_volume(drive_root: &str) -> bool {
        let root_w = utf16_z(drive_root);
        let mut fs_name = [0u16; 32];
        let ok = unsafe {
            GetVolumeInformationW(
                root_w.as_ptr(),
                std::ptr::null_mut(),
                0,
                std::ptr::null_mut(),
                std::ptr::null_mut(),
                std::ptr::null_mut(),
                fs_name.as_mut_ptr(),
                fs_name.len() as u32,
            )
        };
        if ok == 0 {
            return false;
        }
        let len = fs_name.iter().position(|&c| c == 0).unwrap_or(fs_name.len());
        String::from_utf16_lossy(&fs_name[..len]).eq_ignore_ascii_case("NTFS")
    }

    fn read_at_offset(handle: *mut c_void, offset: i64, buf: &mut [u8]) -> io::Result<usize> {
        let mut new_pos: i64 = 0;
        let seek_ok = unsafe { SetFilePointerEx(handle, offset, &mut new_pos, FILE_BEGIN) };
        if seek_ok == 0 {
            return Err(io::Error::last_os_error());
        }
        let mut read_bytes: u32 = 0;
        let ok = unsafe {
            ReadFile(
                handle,
                buf.as_mut_ptr() as *mut c_void,
                buf.len() as u32,
                &mut read_bytes,
                std::ptr::null_mut(),
            )
        };
        if ok == 0 {
            return Err(io::Error::last_os_error());
        }
        Ok(read_bytes as usize)
    }

    struct MftEntry {
        parent_frn: u64,
        name: String,
        is_dir: bool,
        attrs: u32,
        reparse_tag: u32,
        logical_bytes: u64,
        physical_bytes: u64,
        has_unnamed_data: bool,
    }

    pub fn try_scan_ntfs_mft(
        root: &str,
        max_depth: u32,
        cancel: &AtomicBool,
        progress: ProgressFn<'_>,
        snapshot: Option<SnapshotFn<'_>>,
    ) -> Result<ScanResult, io::Error> {
        let Some(drive_root) = parse_drive_root(root) else {
            return Err(io::Error::new(
                io::ErrorKind::InvalidInput,
                "not a volume root",
            ));
        };
        if !is_ntfs_volume(&drive_root) {
            return Err(io::Error::new(
                io::ErrorKind::Unsupported,
                "volume is not NTFS",
            ));
        }

        let dev_path = format!("\\\\.\\{}", &drive_root[..2]);
        let dev_w = utf16_z(&dev_path);
        let handle = unsafe {
            CreateFileW(
                dev_w.as_ptr(),
                GENERIC_READ,
                FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE,
                std::ptr::null(),
                OPEN_EXISTING,
                FILE_FLAG_SEQUENTIAL_SCAN,
                std::ptr::null_mut(),
            )
        };
        if handle == INVALID_HANDLE_VALUE || handle.is_null() {
            return Err(io::Error::last_os_error());
        }
        let _guard = HandleGuard(handle);

        let mut vol_data = NtfsVolumeDataBuffer::default();
        let mut returned: u32 = 0;
        let ok = unsafe {
            DeviceIoControl(
                handle,
                FSCTL_GET_NTFS_VOLUME_DATA,
                std::ptr::null(),
                0,
                &mut vol_data as *mut _ as *mut c_void,
                size_of::<NtfsVolumeDataBuffer>() as u32,
                &mut returned,
                std::ptr::null_mut(),
            )
        };
        if ok == 0 {
            return Err(io::Error::last_os_error());
        }

        let bytes_per_sector = vol_data.bytes_per_sector as usize;
        let bytes_per_cluster = vol_data.bytes_per_cluster as u64;
        let rec_size = vol_data.bytes_per_file_record_segment as usize;
        let mft_valid_len = vol_data.mft_valid_data_length.max(0) as u64;

        if bytes_per_sector == 0
            || bytes_per_cluster == 0
            || rec_size < 512
            || rec_size > 16384
            || !rec_size.is_multiple_of(bytes_per_sector)
            || mft_valid_len == 0
        {
            return Err(io::Error::new(
                io::ErrorKind::InvalidData,
                "invalid NTFS volume geometry",
            ));
        }

        // Read Record 0 ($MFT) to extract exact MFT data runs on disk.
        let rec0_buf_len = rec_size.max(bytes_per_sector);
        let mut rec0 = vec![0u8; rec0_buf_len];
        let mft_start_offset = vol_data.mft_start_lcn.saturating_mul(bytes_per_cluster as i64);
        let n0 = read_at_offset(handle, mft_start_offset, &mut rec0)?;
        if n0 < rec_size {
            return Err(io::Error::new(
                io::ErrorKind::UnexpectedEof,
                "short read on MFT record 0",
            ));
        }
        apply_usa_fixup(&mut rec0[..rec_size], bytes_per_sector).map_err(|_| {
            io::Error::new(io::ErrorKind::InvalidData, "invalid USA fixup on MFT record 0")
        })?;
        let Some(parsed0) = parse_mft_record(&rec0[..rec_size], 0, true) else {
            return Err(io::Error::new(
                io::ErrorKind::InvalidData,
                "failed to parse MFT record 0",
            ));
        };
        if parsed0.has_attribute_list || parsed0.data_runs.is_empty() {
            return Err(io::Error::new(
                io::ErrorKind::Unsupported,
                "MFT record 0 uses attribute list or empty runs; falling back",
            ));
        }

        let started = Instant::now();
        let estimated_records = (mft_valid_len / rec_size as u64) as usize;
        let mut entries: HashMap<u64, MftEntry> =
            HashMap::with_capacity(estimated_records.min(2_000_000));
        let mut ext_records: Vec<ParsedMftRecord> = Vec::new();

        // Stream MFT runs in 1 MB aligned sequential chunks.
        let chunk_target = (1024 * 1024 / rec_size).max(1) * rec_size;
        let mut chunk_buf = vec![0u8; chunk_target];
        let mut total_mft_bytes_read = 0u64;
        let mut current_frn = 0u64;
        let mut scanned_files = 0u64;
        let mut scanned_dirs = 0u64;
        let mut scanned_bytes = 0u64;
        let mut last_progress = Instant::now();
        let mut last_snapshot = Instant::now();

        for run in &parsed0.data_runs {
            if cancel.load(Ordering::Relaxed) {
                return Err(io::Error::new(io::ErrorKind::Interrupted, "scan cancelled"));
            }
            if total_mft_bytes_read >= mft_valid_len {
                break;
            }
            let run_bytes = run
                .cluster_count
                .saturating_mul(bytes_per_cluster)
                .min(mft_valid_len.saturating_sub(total_mft_bytes_read));
            let mut run_off = 0u64;
            let run_disk_start = (run.lcn as u64).saturating_mul(bytes_per_cluster);

            while run_off < run_bytes {
                if cancel.load(Ordering::Relaxed) {
                    return Err(io::Error::new(io::ErrorKind::Interrupted, "scan cancelled"));
                }
                let rem = (run_bytes - run_off) as usize;
                let to_read = rem.min(chunk_buf.len());
                // Align down to sector boundary
                let aligned_read = (to_read / bytes_per_sector) * bytes_per_sector;
                if aligned_read < rec_size {
                    break;
                }
                let disk_off = run_disk_start.saturating_add(run_off) as i64;
                let got = read_at_offset(handle, disk_off, &mut chunk_buf[..aligned_read])?;
                if got < rec_size {
                    break;
                }
                let valid_recs = got / rec_size;
                for i in 0..valid_recs {
                    let rec_slice = &mut chunk_buf[i * rec_size..(i + 1) * rec_size];
                    let frn_here = current_frn;
                    current_frn += 1;

                    if apply_usa_fixup(rec_slice, bytes_per_sector).is_err() {
                        continue;
                    }
                    let Some(parsed) = parse_mft_record(rec_slice, frn_here, false) else {
                        continue;
                    };
                    if parsed.base_frn != 0 && parsed.base_frn != parsed.frn {
                        ext_records.push(parsed);
                        continue;
                    }
                    // Skip NTFS system metadata records (FRN 0..15 except root FRN 5)
                    if parsed.frn < 16 && parsed.frn != NTFS_ROOT_FRN {
                        continue;
                    }

                    let combined_attrs = parsed.std_attrs | parsed.fn_attrs;
                    if parsed.is_dir {
                        scanned_dirs += 1;
                    } else {
                        scanned_files += 1;
                        let cloud = is_cloud_only_attributes(combined_attrs, parsed.reparse_tag);
                        if !cloud {
                            scanned_bytes = scanned_bytes.saturating_add(parsed.physical_bytes);
                        }
                    }

                    entries.insert(
                        parsed.frn,
                        MftEntry {
                            parent_frn: parsed.parent_frn,
                            name: parsed.name,
                            is_dir: parsed.is_dir,
                            attrs: combined_attrs,
                            reparse_tag: parsed.reparse_tag,
                            logical_bytes: parsed.logical_bytes,
                            physical_bytes: parsed.physical_bytes,
                            has_unnamed_data: parsed.has_unnamed_data,
                        },
                    );
                }

                run_off += (valid_recs * rec_size) as u64;
                total_mft_bytes_read += (valid_recs * rec_size) as u64;

                if last_progress.elapsed().as_millis() >= 120 {
                    progress(scanned_files, scanned_dirs, scanned_bytes);
                    last_progress = Instant::now();
                }
                if let Some(snap_cb) = snapshot {
                    if scanned_bytes > 0
                        && entries.len() >= 1024
                        && last_snapshot.elapsed().as_millis() >= 350
                    {
                        if let Some(partial_tree) = build_partial_mft_tree(&drive_root, &entries) {
                            let partial_res = finalize_partial_snapshot(
                                partial_tree,
                                drive_root.clone(),
                                "ntfs_mft",
                                started.elapsed().as_millis() as u64,
                                2,
                                Some(scanned_files),
                                Some(scanned_dirs),
                            );
                            snap_cb(&partial_res);
                        }
                        last_snapshot = Instant::now();
                    }
                }
            }
        }

        // Merge extension records ($DATA, $REPARSE_POINT, $FILE_NAME) into their base FRNs
        for ext in ext_records {
            if let Some(base) = entries.get_mut(&ext.base_frn) {
                if ext.has_unnamed_data && !base.has_unnamed_data {
                    base.logical_bytes = ext.logical_bytes;
                    base.physical_bytes = ext.physical_bytes;
                    base.has_unnamed_data = true;
                }
                if ext.reparse_tag != 0 && base.reparse_tag == 0 {
                    base.reparse_tag = ext.reparse_tag;
                }
                base.attrs |= ext.std_attrs | ext.fn_attrs;
                if base.name.is_empty() && !ext.name.is_empty() {
                    base.name = ext.name;
                    base.parent_frn = ext.parent_frn;
                }
            }
        }

        // Build parent -> children adjacency list
        let mut children_map: HashMap<u64, Vec<u64>> = HashMap::with_capacity(entries.len() / 8 + 16);
        for (&frn, entry) in &entries {
            if frn == NTFS_ROOT_FRN {
                continue;
            }
            if entry.name.is_empty() || entry.name == "." || entry.name.starts_with('$') {
                continue;
            }
            children_map.entry(entry.parent_frn).or_default().push(frn);
        }

        let root_tree = build_tree_from_mft(
            NTFS_ROOT_FRN,
            &drive_root,
            &drive_root,
            &entries,
            &children_map,
            0,
        );

        progress(scanned_files, scanned_dirs, scanned_bytes);
        let elapsed_ms = started.elapsed().as_millis() as u64;
        Ok(finalize_scan(
            root_tree,
            drive_root,
            "ntfs_mft",
            elapsed_ms,
            max_depth,
        ))
    }

    fn build_partial_mft_tree(
        drive_root: &str,
        entries: &HashMap<u64, MftEntry>,
    ) -> Option<TreeNode> {
        // Resolve every currently-known entry's top-level (depth-1) and depth-2 ancestor FRNs.
        let mut root_node = TreeNode::new_dir(drive_root.to_string(), drive_root.to_string());
        let base_trim = drive_root.trim_end_matches('\\');

        // Map depth-1 FRN -> (phys, logi, files, dirs, depth2_map)
        let mut top_agg: HashMap<u64, (u64, u64, u64, u64, HashMap<u64, (u64, u64, u64, u64)>)> =
            HashMap::new();
        let mut root_direct_files: Vec<TreeNode> = Vec::new();
        let mut root_phys = 0u64;
        let mut root_logi = 0u64;
        let mut root_files = 0u64;
        let mut root_dirs = 0u64;

        for (&frn, entry) in entries {
            if frn == NTFS_ROOT_FRN || entry.name.is_empty() || entry.name.starts_with('$') {
                continue;
            }
            if entry.is_dir {
                continue;
            }
            let cloud_only = is_cloud_only_attributes(entry.attrs, entry.reparse_tag);
            let phys = if cloud_only { 0 } else { entry.physical_bytes };
            let logi = entry.logical_bytes;
            if phys == 0 && logi == 0 {
                continue;
            }
            if entry.parent_frn == NTFS_ROOT_FRN {
                root_phys = root_phys.saturating_add(phys);
                root_logi = root_logi.saturating_add(logi);
                root_files += 1;
                if phys >= 16 * 1024 * 1024 {
                    let sparse = is_sparse_file(entry.attrs, logi, phys, cloud_only);
                    root_direct_files.push(TreeNode::new_file(
                        entry.name.clone(),
                        format!("{}\\{}", base_trim, entry.name),
                        phys,
                        logi,
                        cloud_only,
                        sparse,
                    ));
                }
                continue;
            }

            // Walk up to NTFS_ROOT_FRN (capped at 32 hops to guard cycles)
            let mut cur = entry.parent_frn;
            let mut prev = 0u64;
            let mut prev2 = 0u64;
            let mut reached = false;
            for _ in 0..32 {
                if cur == NTFS_ROOT_FRN {
                    reached = true;
                    break;
                }
                let Some(parent_entry) = entries.get(&cur) else {
                    break;
                };
                prev2 = prev;
                prev = cur;
                cur = parent_entry.parent_frn;
            }
            if !reached || prev == 0 {
                continue;
            }
            let d1 = top_agg.entry(prev).or_default();
            d1.0 = d1.0.saturating_add(phys);
            d1.1 = d1.1.saturating_add(logi);
            d1.2 += 1;
            if prev2 != 0 {
                let d2 = d1.4.entry(prev2).or_default();
                d2.0 = d2.0.saturating_add(phys);
                d2.1 = d2.1.saturating_add(logi);
                d2.2 += 1;
            }
            root_phys = root_phys.saturating_add(phys);
            root_logi = root_logi.saturating_add(logi);
            root_files += 1;
        }

        if root_phys == 0 {
            return None;
        }

        for f in root_direct_files {
            root_node.children.push(f);
        }
        for (d1_frn, (p1, l1, f1, _, d2_map)) in top_agg {
            let Some(e1) = entries.get(&d1_frn) else {
                continue;
            };
            if e1.name.is_empty() || e1.name.starts_with('$') {
                continue;
            }
            let d1_path = format!("{}\\{}", base_trim, e1.name);
            let mut d1_node = TreeNode::new_dir(e1.name.clone(), d1_path.clone());
            d1_node.physical_bytes = p1;
            d1_node.logical_bytes = l1;
            d1_node.file_count = f1;
            d1_node.dir_count = d2_map.len() as u64;
            for (d2_frn, (p2, l2, f2, _)) in d2_map {
                let Some(e2) = entries.get(&d2_frn) else {
                    continue;
                };
                if e2.name.is_empty() || e2.name.starts_with('$') {
                    continue;
                }
                let d2_path = format!("{}\\{}", d1_path, e2.name);
                let mut d2_node = TreeNode::new_dir(e2.name.clone(), d2_path);
                d2_node.physical_bytes = p2;
                d2_node.logical_bytes = l2;
                d2_node.file_count = f2;
                d1_node.children.push(d2_node);
            }
            root_dirs += 1 + d1_node.dir_count;
            root_node.children.push(d1_node);
        }

        root_node.physical_bytes = root_phys;
        root_node.logical_bytes = root_logi;
        root_node.file_count = root_files;
        root_node.dir_count = root_dirs;
        Some(root_node)
    }

    fn build_tree_from_mft(
        frn: u64,
        name: &str,
        full_path: &str,
        entries: &HashMap<u64, MftEntry>,
        children_map: &HashMap<u64, Vec<u64>>,
        depth: u32,
    ) -> TreeNode {
        let mut node = TreeNode::new_dir(name.to_string(), full_path.to_string());
        if depth > 128 {
            return node;
        }
        let Some(child_frns) = children_map.get(&frn) else {
            return node;
        };
        node.children.reserve(child_frns.len());
        let base_trim = full_path.trim_end_matches('\\');

        for &cfrn in child_frns {
            let Some(entry) = entries.get(&cfrn) else {
                continue;
            };
            let child_path = format!("{}\\{}", base_trim, entry.name);
            if entry.is_dir {
                // Do not traverse directory reparse points (junctions/symlinks) to avoid double counting
                if (entry.attrs & FILE_ATTRIBUTE_REPARSE_POINT) != 0 {
                    continue;
                }
                let child_node = build_tree_from_mft(
                    cfrn,
                    &entry.name,
                    &child_path,
                    entries,
                    children_map,
                    depth + 1,
                );
                node.children.push(child_node);
            } else {
                let cloud_only = is_cloud_only_attributes(entry.attrs, entry.reparse_tag);
                let physical = if cloud_only { 0 } else { entry.physical_bytes };
                let sparse =
                    is_sparse_file(entry.attrs, entry.logical_bytes, physical, cloud_only);
                node.children.push(TreeNode::new_file(
                    entry.name.clone(),
                    child_path,
                    physical,
                    entry.logical_bytes,
                    cloud_only,
                    sparse,
                ));
            }
        }
        node
    }
}

#[cfg(windows)]
pub fn try_scan_ntfs_mft(
    root: &str,
    max_depth: u32,
    cancel: &AtomicBool,
    progress: ProgressFn<'_>,
    snapshot: Option<SnapshotFn<'_>>,
) -> Result<ScanResult, std::io::Error> {
    win::try_scan_ntfs_mft(root, max_depth, cancel, progress, snapshot)
}

#[cfg(not(windows))]
pub fn try_scan_ntfs_mft(
    _root: &str,
    _max_depth: u32,
    _cancel: &AtomicBool,
    _progress: ProgressFn<'_>,
    _snapshot: Option<SnapshotFn<'_>>,
) -> Result<ScanResult, std::io::Error> {
    Err(std::io::Error::new(
        std::io::ErrorKind::Unsupported,
        "NTFS MFT mode is Windows-only",
    ))
}

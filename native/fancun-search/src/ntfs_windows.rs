#[cfg(windows)]
mod win {
    use std::collections::{HashMap, HashSet};
    use std::ffi::c_void;
    use std::io;
    use std::mem::size_of;
    use std::path::{Path, PathBuf};

    use crate::codec::{mmap_binary_index_v2, publish_versioned_snapshot};
    use crate::index::{ArenaBuilder, ArenaIndex};

    const GENERIC_READ: u32 = 0x8000_0000;
    const FILE_SHARE_READ: u32 = 0x0000_0001;
    const FILE_SHARE_WRITE: u32 = 0x0000_0002;
    const FILE_SHARE_DELETE: u32 = 0x0000_0004;
    const OPEN_EXISTING: u32 = 3;
    const FILE_ATTRIBUTE_NORMAL: u32 = 0x0000_0080;
    const FILE_ATTRIBUTE_DIRECTORY: u32 = 0x0000_0010;
    const DRIVE_FIXED: u32 = 3;
    const FSCTL_ENUM_USN_DATA: u32 = 0x0009_00b3;
    const FSCTL_QUERY_USN_JOURNAL: u32 = 0x0009_00f4;
    const ERROR_HANDLE_EOF: i32 = 38;
    const INVALID_HANDLE_VALUE: *mut c_void = (-1isize) as *mut c_void;

    #[repr(C)]
    struct UsnJournalDataV0 {
        usn_journal_id: u64,
        first_usn: i64,
        next_usn: i64,
        lowest_valid_usn: i64,
        max_usn: i64,
        maximum_size: u64,
        allocation_delta: u64,
    }

    #[repr(C)]
    struct MftEnumDataV0 {
        start_file_reference_number: u64,
        low_usn: i64,
        high_usn: i64,
    }

    #[link(name = "kernel32")]
    extern "system" {
        fn GetLogicalDrives() -> u32;
        fn GetDriveTypeW(lpRootPathName: *const u16) -> u32;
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
        fn CloseHandle(hObject: *mut c_void) -> i32;
    }

    struct RawNode {
        ref_id: u64,
        parent: u64,
        name_off: u32,
        name_len: u16,
        is_dir: bool,
    }

    pub struct FilterSpec {
        pub exclude_prefixes: Vec<String>,
        pub exclude_segments: HashSet<String>,
        pub exclude_exts: HashSet<String>,
        pub include_exts: HashSet<String>,
    }

    impl FilterSpec {
        pub fn parse(spec: &str) -> Self {
            let mut out = Self {
                exclude_prefixes: Vec::new(),
                exclude_segments: HashSet::new(),
                exclude_exts: HashSet::new(),
                include_exts: HashSet::new(),
            };
            for line in spec.lines() {
                let mut parts = line.splitn(2, '\t');
                let tag = parts.next().unwrap_or("");
                let val = parts.next().unwrap_or("").trim().to_ascii_lowercase();
                if val.is_empty() {
                    continue;
                }
                match tag {
                    "F" => out.exclude_prefixes.push(val),
                    "S" => {
                        out.exclude_segments.insert(val);
                    }
                    "X" => {
                        out.exclude_exts.insert(val);
                    }
                    "I" => {
                        out.include_exts.insert(val);
                    }
                    _ => {}
                }
            }
            out
        }

        #[inline]
        fn excludes_dir(&self, lower_dir: &str) -> bool {
            for pref in &self.exclude_prefixes {
                if lower_dir == pref.trim_end_matches('\\') || lower_dir.starts_with(pref.as_str()) {
                    return true;
                }
            }
            if !self.exclude_segments.is_empty() {
                for seg in lower_dir.split('\\') {
                    if !seg.is_empty() && self.exclude_segments.contains(seg) {
                        return true;
                    }
                }
            }
            false
        }

        #[inline]
        fn excludes_file(&self, lower_name: &str, dir_excluded: bool) -> bool {
            if !self.include_exts.is_empty() {
                if let Some(dot) = lower_name.rfind('.') {
                    if dot > 0 && self.include_exts.contains(&lower_name[dot..]) {
                        return false;
                    }
                }
            }
            if dir_excluded {
                return true;
            }
            if !self.exclude_segments.is_empty() && self.exclude_segments.contains(lower_name) {
                return true;
            }
            if !self.exclude_exts.is_empty() {
                if let Some(dot) = lower_name.rfind('.') {
                    if dot > 0 && self.exclude_exts.contains(&lower_name[dot..]) {
                        return true;
                    }
                }
            }
            false
        }
    }

    fn utf16_z(s: &str) -> Vec<u16> {
        let mut v: Vec<u16> = s.encode_utf16().collect();
        v.push(0);
        v
    }

    fn fixed_ntfs_volumes() -> Vec<String> {
        let mask = unsafe { GetLogicalDrives() };
        let mut vols = Vec::new();
        for i in 0..26u8 {
            if (mask & (1 << i)) == 0 {
                continue;
            }
            let root = format!("{}:\\", (b'A' + i) as char);
            let root_w = utf16_z(&root);
            if unsafe { GetDriveTypeW(root_w.as_ptr()) } != DRIVE_FIXED {
                continue;
            }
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
            if ok != 0 {
                let len = fs_name.iter().position(|&c| c == 0).unwrap_or(fs_name.len());
                let name = String::from_utf16_lossy(&fs_name[..len]);
                if name.eq_ignore_ascii_case("NTFS") {
                    vols.push(root);
                }
            }
        }
        vols
    }

    fn enumerate_volume(vol_root: &str, nodes: &mut Vec<RawNode>, names: &mut Vec<u8>) -> io::Result<()> {
        let dev = format!("\\\\.\\{}", &vol_root[..2]);
        let dev_w = utf16_z(&dev);
        let handle = unsafe {
            CreateFileW(
                dev_w.as_ptr(),
                GENERIC_READ,
                FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE,
                std::ptr::null(),
                OPEN_EXISTING,
                FILE_ATTRIBUTE_NORMAL,
                std::ptr::null_mut(),
            )
        };
        if handle == INVALID_HANDLE_VALUE || handle.is_null() {
            return Err(io::Error::last_os_error());
        }

        struct HandleGuard(*mut c_void);
        impl Drop for HandleGuard {
            fn drop(&mut self) {
                unsafe {
                    CloseHandle(self.0);
                }
            }
        }
        let _guard = HandleGuard(handle);

        let mut journal = UsnJournalDataV0 {
            usn_journal_id: 0,
            first_usn: 0,
            next_usn: 0,
            lowest_valid_usn: 0,
            max_usn: 0,
            maximum_size: 0,
            allocation_delta: 0,
        };
        let mut returned: u32 = 0;
        let ok = unsafe {
            DeviceIoControl(
                handle,
                FSCTL_QUERY_USN_JOURNAL,
                std::ptr::null(),
                0,
                &mut journal as *mut _ as *mut c_void,
                size_of::<UsnJournalDataV0>() as u32,
                &mut returned,
                std::ptr::null_mut(),
            )
        };
        if ok == 0 {
            return Err(io::Error::last_os_error());
        }

        let mut input = MftEnumDataV0 {
            start_file_reference_number: 0,
            low_usn: 0,
            high_usn: journal.next_usn,
        };
        let mut buf = vec![0u8; 1024 * 1024];
        let mut utf16_scratch: Vec<u16> = Vec::with_capacity(260);
        let mut utf8_scratch = String::with_capacity(260);

        loop {
            let mut bytes_ret: u32 = 0;
            let res = unsafe {
                DeviceIoControl(
                    handle,
                    FSCTL_ENUM_USN_DATA,
                    &input as *const _ as *const c_void,
                    size_of::<MftEnumDataV0>() as u32,
                    buf.as_mut_ptr() as *mut c_void,
                    buf.len() as u32,
                    &mut bytes_ret,
                    std::ptr::null_mut(),
                )
            };
            if res == 0 {
                let err = io::Error::last_os_error();
                if err.raw_os_error() == Some(ERROR_HANDLE_EOF) {
                    break;
                }
                return Err(err);
            }
            if bytes_ret <= 8 {
                break;
            }
            input.start_file_reference_number =
                u64::from_le_bytes(buf[0..8].try_into().unwrap());

            let slice = &buf[8..bytes_ret as usize];
            let mut offset = 0usize;
            while offset + 60 <= slice.len() {
                let rec = &slice[offset..];
                let rec_len = u32::from_le_bytes(rec[0..4].try_into().unwrap()) as usize;
                if rec_len == 0 || offset + rec_len > slice.len() {
                    break;
                }
                let major = u16::from_le_bytes(rec[4..6].try_into().unwrap());
                if major == 2 {
                    let name_len = u16::from_le_bytes(rec[56..58].try_into().unwrap()) as usize;
                    let name_off = u16::from_le_bytes(rec[58..60].try_into().unwrap()) as usize;
                    if name_len > 0 && name_off + name_len <= rec_len {
                        let ref_id = u64::from_le_bytes(rec[8..16].try_into().unwrap());
                        let parent = u64::from_le_bytes(rec[16..24].try_into().unwrap());
                        let attrs = u32::from_le_bytes(rec[52..56].try_into().unwrap());

                        let raw_u16 = &rec[name_off..name_off + name_len];
                        utf16_scratch.clear();
                        for pair in raw_u16.chunks_exact(2) {
                            utf16_scratch.push(u16::from_le_bytes([pair[0], pair[1]]));
                        }
                        utf8_scratch.clear();
                        for ch in std::char::decode_utf16(utf16_scratch.iter().copied()) {
                            utf8_scratch.push(ch.unwrap_or('\u{FFFD}'));
                        }
                        let trimmed = utf8_scratch.trim();
                        if !trimmed.is_empty() && names.len() <= u32::MAX as usize {
                            let off = names.len() as u32;
                            let bytes = trimmed.as_bytes();
                            let blen = bytes.len().min(u16::MAX as usize);
                            names.extend_from_slice(&bytes[..blen]);
                            nodes.push(RawNode {
                                ref_id,
                                parent,
                                name_off: off,
                                name_len: blen as u16,
                                is_dir: (attrs & FILE_ATTRIBUTE_DIRECTORY) != 0,
                            });
                        }
                    }
                }
                offset += rec_len;
            }
        }

        Ok(())
    }

    pub struct BuildSummary {
        pub count: usize,
        pub volumes: Vec<String>,
        pub snapshot_path: PathBuf,
    }

    fn build_owned_ntfs(filter_spec: &str) -> io::Result<ArenaIndex> {
        let volumes = fixed_ntfs_volumes();
        if volumes.is_empty() {
            return Err(io::Error::new(io::ErrorKind::NotFound, "no fixed NTFS volumes"));
        }
        let filter = FilterSpec::parse(filter_spec);
        let mut builder = ArenaBuilder::with_capacity(512 * 1024);
        let mut last_err: Option<io::Error> = None;

        for vol in &volumes {
            let mut nodes: Vec<RawNode> = Vec::with_capacity(256 * 1024);
            let mut names: Vec<u8> = Vec::with_capacity(8 * 1024 * 1024);
            if let Err(e) = enumerate_volume(vol, &mut nodes, &mut names) {
                last_err = Some(e);
                continue;
            }
            builder.add_volume(vol);

            let mut dir_nodes: HashMap<u64, usize> = HashMap::with_capacity(nodes.len() / 8 + 64);
            for (i, n) in nodes.iter().enumerate() {
                if n.is_dir {
                    dir_nodes.insert(n.ref_id, i);
                }
            }

            let mut dir_cache: HashMap<u64, (String, bool)> =
                HashMap::with_capacity(dir_nodes.len() + 16);
            let mut dir_id_cache: HashMap<u64, u32> = HashMap::with_capacity(dir_nodes.len() + 16);

            let vol_trimmed = vol.trim_end_matches('\\');
            let root_dir_id = builder.intern_dir(vol);

            for n in &nodes {
                let name = std::str::from_utf8(
                    &names[n.name_off as usize..n.name_off as usize + n.name_len as usize],
                )
                .unwrap_or("");
                if name.is_empty() || name == "." {
                    continue;
                }

                let (parent_dir_id, parent_excluded) = if n.parent == 0 || n.parent == n.ref_id {
                    (root_dir_id, false)
                } else {
                    resolve_dir_chain(
                        n.parent,
                        vol,
                        vol_trimmed,
                        &nodes,
                        &names,
                        &dir_nodes,
                        &filter,
                        &mut dir_cache,
                        &mut dir_id_cache,
                        &mut builder,
                    )
                };

                let lower_name = name.to_ascii_lowercase();
                if filter.excludes_file(&lower_name, parent_excluded) {
                    continue;
                }
                builder.push_with_dir_id(parent_dir_id, name, n.is_dir);
            }
        }

        let idx = builder.finish();
        if idx.count() == 0 {
            return Err(last_err.unwrap_or_else(|| {
                io::Error::new(io::ErrorKind::PermissionDenied, "failed to enumerate NTFS volumes")
            }));
        }
        Ok(idx)
    }

    /// Builds NTFS MFT index, publishes a versioned `FCIDX002` snapshot + `.current` pointer,
    /// and immediately drops the in-memory arena (used by `Fancun.Service` for <25MB idle RAM).
    pub fn build_ntfs_to_disk_only(base_path: &Path, filter_spec: &str) -> io::Result<BuildSummary> {
        let idx = build_owned_ntfs(filter_spec)?;
        let count = idx.count();
        let volumes = idx.volumes.clone();
        let snapshot_path = publish_versioned_snapshot(base_path, &idx)?;
        drop(idx);
        Ok(BuildSummary {
            count,
            volumes,
            snapshot_path,
        })
    }

    /// Builds NTFS MFT index, publishes a versioned `FCIDX002` snapshot, and returns a zero-copy `mmap` index.
    pub fn build_ntfs_index(base_path: &Path, filter_spec: &str) -> io::Result<(ArenaIndex, PathBuf)> {
        let summary = build_ntfs_to_disk_only(base_path, filter_spec)?;
        let mapped = mmap_binary_index_v2(&summary.snapshot_path)?;
        Ok((mapped, summary.snapshot_path))
    }

    #[allow(clippy::too_many_arguments)]
    fn resolve_dir_chain(
        frn: u64,
        vol_root: &str,
        vol_trimmed: &str,
        nodes: &[RawNode],
        names: &[u8],
        dir_nodes: &HashMap<u64, usize>,
        filter: &FilterSpec,
        dir_cache: &mut HashMap<u64, (String, bool)>,
        dir_id_cache: &mut HashMap<u64, u32>,
        builder: &mut ArenaBuilder,
    ) -> (u32, bool) {
        if let Some(&did) = dir_id_cache.get(&frn) {
            let ex = dir_cache.get(&frn).map(|v| v.1).unwrap_or(false);
            return (did, ex);
        }

        let mut chain: Vec<u64> = Vec::with_capacity(16);
        let mut cur = frn;
        let mut base_path = vol_trimmed.to_string();
        let mut base_excluded = false;

        for _ in 0..256 {
            if let Some((cached, ex)) = dir_cache.get(&cur) {
                base_path = cached.clone();
                base_excluded = *ex;
                break;
            }
            let Some(&node_idx) = dir_nodes.get(&cur) else {
                break;
            };
            chain.push(cur);
            let parent = nodes[node_idx].parent;
            if parent == 0 || parent == cur {
                break;
            }
            cur = parent;
        }

        for &id in chain.iter().rev() {
            let n = &nodes[dir_nodes[&id]];
            let seg = std::str::from_utf8(
                &names[n.name_off as usize..n.name_off as usize + n.name_len as usize],
            )
            .unwrap_or("");
            if !seg.is_empty() && seg != "." {
                base_path.push('\\');
                base_path.push_str(seg);
            }
            if !base_excluded {
                let lower = base_path.to_ascii_lowercase();
                base_excluded = filter.excludes_dir(&lower);
            }
            dir_cache.insert(id, (base_path.clone(), base_excluded));
            let dir_str = if base_path.len() == 2 && base_path.as_bytes()[1] == b':' {
                vol_root
            } else {
                base_path.as_str()
            };
            let did = builder.intern_dir(dir_str);
            dir_id_cache.insert(id, did);
        }

        if let Some(&did) = dir_id_cache.get(&frn) {
            let ex = dir_cache.get(&frn).map(|v| v.1).unwrap_or(false);
            (did, ex)
        } else {
            (builder.intern_dir(vol_root), false)
        }
    }
}

#[cfg(windows)]
pub use win::{build_ntfs_index, build_ntfs_to_disk_only, BuildSummary};

#[cfg(not(windows))]
pub struct BuildSummary {
    pub count: usize,
    pub volumes: Vec<String>,
    pub snapshot_path: std::path::PathBuf,
}

#[cfg(not(windows))]
pub fn build_ntfs_to_disk_only(
    _base_path: &std::path::Path,
    _filter_spec: &str,
) -> std::io::Result<BuildSummary> {
    Err(std::io::Error::new(
        std::io::ErrorKind::Unsupported,
        "NTFS MFT enumeration is only supported on Windows",
    ))
}

#[cfg(not(windows))]
pub fn build_ntfs_index(
    _base_path: &std::path::Path,
    _filter_spec: &str,
) -> std::io::Result<(crate::index::ArenaIndex, std::path::PathBuf)> {
    Err(std::io::Error::new(
        std::io::ErrorKind::Unsupported,
        "NTFS MFT enumeration is only supported on Windows",
    ))
}

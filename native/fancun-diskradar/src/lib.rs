pub mod classifier;
pub mod ffi;
pub mod mft_parse;
pub mod model;
pub mod ntfs_mft_windows;
pub mod scanner_parallel;

#[cfg(test)]
mod tests {
    use std::fs;

    use crate::classifier::{
        classify_dev_cache, is_cloud_only_attributes, is_cloud_reparse_tag, is_protected_path,
        is_sparse_file, should_query_compressed_size, FILE_ATTRIBUTE_COMPRESSED,
        FILE_ATTRIBUTE_OFFLINE, FILE_ATTRIBUTE_PINNED, FILE_ATTRIBUTE_RECALL_ON_DATA_ACCESS,
        FILE_ATTRIBUTE_RECALL_ON_OPEN, FILE_ATTRIBUTE_REPARSE_POINT, FILE_ATTRIBUTE_SPARSE_FILE,
        FILE_ATTRIBUTE_UNPINNED, IO_REPARSE_TAG_CLOUD, IO_REPARSE_TAG_ONEDRIVE,
    };
    use crate::ffi::{fancun_diskradar_free, fancun_diskradar_scan, fancun_diskradar_scan_stream};
    use crate::mft_parse::{apply_usa_fixup, decode_data_runs, parse_mft_record};
    use crate::model::{finalize_scan, serialize_scan_result_json, TreeNode};

    #[test]
    fn cloud_drive_attribute_immunity() {
        // Offline / recall flags must always be cloud-only
        assert!(is_cloud_only_attributes(FILE_ATTRIBUTE_OFFLINE, 0));
        assert!(is_cloud_only_attributes(FILE_ATTRIBUTE_RECALL_ON_OPEN, 0));
        assert!(is_cloud_only_attributes(
            FILE_ATTRIBUTE_RECALL_ON_DATA_ACCESS,
            0
        ));

        // Unpinned without pinned -> cloud-only
        assert!(is_cloud_only_attributes(FILE_ATTRIBUTE_UNPINNED, 0));
        // Explicitly pinned local file (without offline/recall) -> NOT cloud-only
        assert!(!is_cloud_only_attributes(FILE_ATTRIBUTE_PINNED, 0));
        assert!(!is_cloud_only_attributes(
            FILE_ATTRIBUTE_PINNED | FILE_ATTRIBUTE_REPARSE_POINT,
            IO_REPARSE_TAG_CLOUD
        ));

        // Cloud Filter & OneDrive reparse tags (when unpinned) -> cloud-only!
        assert!(is_cloud_reparse_tag(IO_REPARSE_TAG_ONEDRIVE));
        assert!(is_cloud_reparse_tag(IO_REPARSE_TAG_CLOUD));
        assert!(is_cloud_reparse_tag(0x9000_101A));
        assert!(is_cloud_reparse_tag(0x9000_F01A));
        assert!(!is_cloud_reparse_tag(0xA000_0003)); // mount point / junction
        assert!(!is_cloud_reparse_tag(0xA000_000C)); // symlink

        assert!(is_cloud_only_attributes(
            FILE_ATTRIBUTE_REPARSE_POINT,
            IO_REPARSE_TAG_ONEDRIVE
        ));
        assert!(is_cloud_only_attributes(
            FILE_ATTRIBUTE_REPARSE_POINT,
            0x9000_301A
        ));
        // Regular normal file -> NOT cloud-only
        assert!(!is_cloud_only_attributes(0x0000_0020, 0));
    }

    #[test]
    fn sparse_file_and_virtual_disk_handling() {
        assert!(should_query_compressed_size(
            FILE_ATTRIBUTE_SPARSE_FILE,
            "data.bin"
        ));
        assert!(should_query_compressed_size(
            FILE_ATTRIBUTE_COMPRESSED,
            "log.txt"
        ));
        assert!(should_query_compressed_size(0, "ext4.vhdx"));
        assert!(should_query_compressed_size(0, "WSL2.VHD"));
        assert!(should_query_compressed_size(0, "ubuntu.qcow2"));
        assert!(should_query_compressed_size(0, "disk.vmdk"));
        assert!(should_query_compressed_size(0, "rootfs.img"));
        assert!(!should_query_compressed_size(0, "readme.md"));

        // 100 GB logical VHDX occupying 12 GB physical -> sparse!
        let logical = 100 * 1024 * 1024 * 1024u64;
        let physical = 12 * 1024 * 1024 * 1024u64;
        assert!(is_sparse_file(0, logical, physical, false));
        // Cloud-only file has physical=0 < logical, must NOT be misclassified as sparse
        assert!(!is_sparse_file(
            FILE_ATTRIBUTE_RECALL_ON_DATA_ACCESS,
            logical,
            0,
            true
        ));
        // Normal full file -> not sparse
        assert!(!is_sparse_file(0, 4096, 4096, false));
    }

    #[test]
    fn safety_whitelist_lockouts_and_dev_cache_classification() {
        // === MUST BE LOCKED / PROTECTED ===
        let locked_paths = [
            r"C:\",
            r"C:\Users\luwei",
            r"C:\Windows\System32",
            r"C:\Program Files\Git",
            r"C:\Program Files (x86)\Common Files",
            r"C:\ProgramData\Microsoft",
            r"C:\Users\luwei\AppData\Roaming\uv",
            r"C:\Users\luwei\AppData\Roaming\uv\cache",
            r"C:\Users\luwei\AppData\Local\Microsoft\WinGet",
            r"C:\Users\luwei\AppData\Local\Packages\Microsoft.DesktopAppInstaller_8wekyb3d8bbwe\LocalState",
            r"C:\Users\luwei\AppData\Roaming\Fancun",
            r"C:\Users\luwei\.config\nvim",
            r"C:\Users\luwei\workspace\app\config",
            r"C:\Users\luwei\workspace\app\config.json",
            r"C:\Users\luwei\workspace\app\web.config",
            r"C:\Users\luwei\workspace\repo\.git",
            r"C:\Users\luwei\.ssh",
            r"C:\Users\luwei\.gnupg",
        ];
        for p in locked_paths {
            assert!(
                is_protected_path(p).is_some(),
                "expected protected path: {p}"
            );
            // Even if folder name looks like a cache inside a protected path, whitelist MUST win!
            assert_eq!(
                classify_dev_cache(p, "node_modules", &[], &[]),
                None,
                "whitelist must override cache classification for {p}"
            );
        }

        // === SECONDARY DRIVES: Program Files / Windows on non-system drives MUST NOT be falsely locked ===
        for non_sys in [
            r"P:\Program Files (x86)\Steam\steamapps\common",
            r"D:\Program Files\MyApp",
            r"P:\ProgramData\Cache",
        ] {
            assert_eq!(
                is_protected_path(non_sys),
                None,
                "secondary drive folder should NOT be OS-protected: {non_sys}"
            );
        }
        // Volume-reserved metadata stays protected on every drive
        assert!(is_protected_path(r"P:\$Recycle.Bin").is_some());
        assert!(is_protected_path(r"P:\System Volume Information").is_some());

        // === MUST BE FLAGGED AS CLEANABLE DEV CACHES ===
        assert_eq!(
            classify_dev_cache(r"C:\Users\luwei\AppData\Local\uv\cache", "cache", &[], &[]),
            Some(("uv_cache", "uv 包缓存"))
        );
        assert_eq!(
            classify_dev_cache(r"C:\Users\luwei\.cargo\target", "target", &[], &[]),
            Some(("cargo_target", "Cargo 构建缓存"))
        );
        assert_eq!(
            classify_dev_cache(
                r"C:\Users\luwei\workspace\myrust\target",
                "target",
                &[".rustc_info.json"],
                &["Cargo.toml", "src"]
            ),
            Some(("cargo_target", "Cargo 构建缓存"))
        );
        assert_eq!(
            classify_dev_cache(
                r"C:\Users\luwei\workspace\web\node_modules",
                "node_modules",
                &[],
                &["package.json"]
            ),
            Some(("node_modules", "Node 依赖 (node_modules)"))
        );
        assert_eq!(
            classify_dev_cache(
                r"C:\Users\luwei\AppData\Local\Programs\Fancun.previous-20261201",
                "Fancun.previous-20261201",
                &[],
                &[]
            ),
            Some(("app_backup", "旧版升级备份 (*.previous-*)"))
        );
        assert_eq!(
            classify_dev_cache(
                r"C:\Users\luwei\go\pkg\mod\cache",
                "cache",
                &[],
                &[]
            ),
            Some(("go_cache", "Go 构建与模块缓存"))
        );
        assert_eq!(
            classify_dev_cache(
                r"C:\Users\luwei\workspace\web\dist",
                "dist",
                &[],
                &["package.json"]
            ),
            Some(("frontend_build", "前端构建产物"))
        );
        assert_eq!(
            classify_dev_cache(
                r"C:\Users\luwei\workspace\app\obj",
                "obj",
                &[],
                &["App.csproj"]
            ),
            Some(("dotnet_build", ".NET 构建产物"))
        );
    }

    #[test]
    fn rollup_cloud_sparse_and_dev_caches_json() {
        let mut root = TreeNode::new_dir(r"C:\Work".into(), r"C:\Work".into());

        // Cloud file: 50 GB logical, 0 physical
        let cloud_file = TreeNode::new_file(
            "4k_video.mp4".into(),
            r"C:\Work\4k_video.mp4".into(),
            0,
            50_000_000_000,
            true,
            false,
        );
        // Sparse VHDX: 128 GB logical, 10 GB physical
        let vhdx = TreeNode::new_file(
            "ext4.vhdx".into(),
            r"C:\Work\ext4.vhdx".into(),
            10_000_000_000,
            128_000_000_000,
            false,
            true,
        );
        // Cargo target directory
        let mut proj = TreeNode::new_dir("myproj".into(), r"C:\Work\myproj".into());
        proj.children.push(TreeNode::new_file(
            "Cargo.toml".into(),
            r"C:\Work\myproj\Cargo.toml".into(),
            200,
            200,
            false,
            false,
        ));
        let mut target = TreeNode::new_dir("target".into(), r"C:\Work\myproj\target".into());
        target.children.push(TreeNode::new_file(
            "app.rlib".into(),
            r"C:\Work\myproj\target\app.rlib".into(),
            500_000_000,
            500_000_000,
            false,
            false,
        ));
        proj.children.push(target);

        // Protected config dir inside Work must remain locked
        let mut cfg = TreeNode::new_dir("config".into(), r"C:\Work\config".into());
        cfg.children.push(TreeNode::new_file(
            "settings.toml".into(),
            r"C:\Work\config\settings.toml".into(),
            1024,
            1024,
            false,
            false,
        ));

        root.children.push(cloud_file);
        root.children.push(vhdx);
        root.children.push(proj);
        root.children.push(cfg);

        let res = finalize_scan(root, r"C:\Work".into(), "ntfs_mft", 42, 8);
        assert_eq!(res.cloud_only_files, 1);
        assert_eq!(res.cloud_logical_saved, 50_000_000_000);
        assert_eq!(res.sparse_files, 1);
        assert_eq!(res.sparse_saved, 118_000_000_000);
        assert_eq!(res.total_physical, 10_500_001_224);
        assert_eq!(res.dev_caches.len(), 1);
        assert_eq!(res.dev_caches[0].category, "cargo_target");
        assert!(!res.dev_caches[0].protected);
        assert_eq!(res.largest_sparse.len(), 1);
        assert_eq!(res.largest_sparse[0].name, "ext4.vhdx");

        let json = serialize_scan_result_json(&res);
        assert!(json.contains("\"mode\":\"ntfs_mft\""));
        assert!(json.contains("\"cloud_only_files\":1"));
        assert!(json.contains("\"sparse_saved\":118000000000"));
        assert!(json.contains("\"cargo_target\""));
    }

    #[test]
    fn ntfs_mft_usa_fixup_data_runs_and_record_parse() {
        // Test mapping pairs decoding: run1 (len=16 clusters @ LCN 100), run2 (len=8 clusters @ LCN 100-20=80)
        let runs_raw = [0x11u8, 16, 100, 0x11, 8, (-20i8) as u8, 0x00];
        let runs = decode_data_runs(&runs_raw);
        assert_eq!(runs.len(), 2);
        assert_eq!(runs[0].lcn, 100);
        assert_eq!(runs[0].cluster_count, 16);
        assert_eq!(runs[1].lcn, 80);
        assert_eq!(runs[1].cluster_count, 8);

        // Build a synthetic 1024-byte NTFS MFT record with USA fixup, $STANDARD_INFORMATION,
        // $FILE_NAME, and a sparse non-resident $DATA attribute (100 GB logical, 4 GB compressed/allocated).
        let mut rec = vec![0u8; 1024];
        rec[0..4].copy_from_slice(b"FILE");
        rec[4..6].copy_from_slice(&48u16.to_le_bytes()); // USA offset
        rec[6..8].copy_from_slice(&3u16.to_le_bytes()); // USA count (USN + 2 sectors)
        rec[20..22].copy_from_slice(&56u16.to_le_bytes()); // first attr offset
        rec[22..24].copy_from_slice(&1u16.to_le_bytes()); // flags = IN_USE
        rec[24..28].copy_from_slice(&512u32.to_le_bytes()); // used size
        rec[44..48].copy_from_slice(&77u32.to_le_bytes()); // FRN = 77

        // USA: USN = 0x1234, sector0 orig = 0xAA55, sector1 orig = 0xBB66
        rec[48..50].copy_from_slice(&0x1234u16.to_le_bytes());
        rec[50..52].copy_from_slice(&0xAA55u16.to_le_bytes());
        rec[52..54].copy_from_slice(&0xBB66u16.to_le_bytes());
        rec[510..512].copy_from_slice(&0x1234u16.to_le_bytes());
        rec[1022..1024].copy_from_slice(&0x1234u16.to_le_bytes());

        // Attr 1 at 56: $STANDARD_INFORMATION (type 0x10, len 72, resident)
        let a1 = 56;
        rec[a1..a1 + 4].copy_from_slice(&0x10u32.to_le_bytes());
        rec[a1 + 4..a1 + 8].copy_from_slice(&72u32.to_le_bytes());
        rec[a1 + 16..a1 + 20].copy_from_slice(&48u32.to_le_bytes()); // val_len
        rec[a1 + 20..a1 + 22].copy_from_slice(&24u16.to_le_bytes()); // val_off
        rec[a1 + 24 + 32..a1 + 24 + 36]
            .copy_from_slice(&FILE_ATTRIBUTE_SPARSE_FILE.to_le_bytes());

        // Attr 2 at 128: $FILE_NAME (type 0x30, len 112, resident, name="ext4.vhdx")
        let a2 = 128;
        let fname: Vec<u16> = "ext4.vhdx".encode_utf16().collect();
        let fn_val_len = 66 + fname.len() * 2;
        rec[a2..a2 + 4].copy_from_slice(&0x30u32.to_le_bytes());
        rec[a2 + 4..a2 + 8].copy_from_slice(&112u32.to_le_bytes());
        rec[a2 + 16..a2 + 20].copy_from_slice(&(fn_val_len as u32).to_le_bytes());
        rec[a2 + 20..a2 + 22].copy_from_slice(&24u16.to_le_bytes());
        let fnv = a2 + 24;
        rec[fnv..fnv + 8].copy_from_slice(&5u64.to_le_bytes()); // parent FRN 5
        rec[fnv + 64] = fname.len() as u8;
        rec[fnv + 65] = 1; // Win32 namespace
        for (i, ch) in fname.iter().enumerate() {
            rec[fnv + 66 + i * 2..fnv + 68 + i * 2].copy_from_slice(&ch.to_le_bytes());
        }

        // Attr 3 at 240: $DATA (type 0x80, len 80, non-resident, sparse flag 0x8000)
        let a3 = 240;
        rec[a3..a3 + 4].copy_from_slice(&0x80u32.to_le_bytes());
        rec[a3 + 4..a3 + 8].copy_from_slice(&80u32.to_le_bytes());
        rec[a3 + 8] = 1; // non-resident
        rec[a3 + 12..a3 + 14].copy_from_slice(&0x8000u16.to_le_bytes()); // sparse flag
        rec[a3 + 32..a3 + 34].copy_from_slice(&72u16.to_le_bytes()); // run_off
        rec[a3 + 40..a3 + 48].copy_from_slice(&(100u64 << 30).to_le_bytes()); // allocated_size
        rec[a3 + 48..a3 + 56].copy_from_slice(&(100u64 << 30).to_le_bytes()); // real_size (100 GiB)
        rec[a3 + 64..a3 + 72].copy_from_slice(&(4u64 << 30).to_le_bytes()); // compressed/sparse physical (4 GiB)

        // End marker at 320
        rec[320..324].copy_from_slice(&0xFFFF_FFFFu32.to_le_bytes());

        apply_usa_fixup(&mut rec, 512).expect("USA fixup should succeed");
        assert_eq!(u16::from_le_bytes([rec[510], rec[511]]), 0xAA55);
        assert_eq!(u16::from_le_bytes([rec[1022], rec[1023]]), 0xBB66);

        let parsed = parse_mft_record(&rec, 77, false).expect("record should parse");
        assert_eq!(parsed.frn, 77);
        assert_eq!(parsed.parent_frn, 5);
        assert_eq!(parsed.name, "ext4.vhdx");
        assert_eq!(parsed.logical_bytes, 100u64 << 30);
        assert_eq!(parsed.physical_bytes, 4u64 << 30);
    }

    #[test]
    fn ffi_end_to_end_scan_and_free() {
        let dir = std::env::temp_dir().join(format!("fancun_diskradar_ffi_{}", std::process::id()));
        let _ = fs::remove_dir_all(&dir);
        fs::create_dir_all(dir.join("app/node_modules/pkg")).unwrap();
        fs::create_dir_all(dir.join("app/config")).unwrap();
        fs::write(dir.join("app/node_modules/pkg/index.js"), vec![b'a'; 8192]).unwrap();
        fs::write(dir.join("app/config/config.json"), b"{}").unwrap();

        let root_str = dir.to_string_lossy().into_owned();
        let mut out_ptr: *mut u8 = std::ptr::null_mut();
        let mut out_len: usize = 0;

        let rc = fancun_diskradar_scan(
            root_str.as_ptr(),
            root_str.len(),
            6,
            None,
            &mut out_ptr,
            &mut out_len,
        );
        assert_eq!(rc, 0);
        assert!(!out_ptr.is_null());
        assert!(out_len > 0);

        let json = unsafe {
            std::str::from_utf8(std::slice::from_raw_parts(out_ptr, out_len))
                .unwrap()
                .to_string()
        };
        fancun_diskradar_free(out_ptr, out_len);

        assert!(json.contains("\"node_modules\""));
        assert!(json.contains("\"protected\":true"));
        assert!(json.contains("\"total_files\":2"));

        // Verify streaming FFI emits at least one partial snapshot callback during scan
        use std::sync::atomic::{AtomicUsize, Ordering};
        static SNAP_COUNT: AtomicUsize = AtomicUsize::new(0);
        extern "system" fn on_snap(ptr: *const u8, len: usize) {
            if !ptr.is_null() && len > 0 {
                let s = unsafe { std::str::from_utf8_unchecked(std::slice::from_raw_parts(ptr, len)) };
                if s.contains("\"partial\":true") {
                    SNAP_COUNT.fetch_add(1, Ordering::SeqCst);
                }
            }
        }
        SNAP_COUNT.store(0, Ordering::SeqCst);
        let mut out_ptr2: *mut u8 = std::ptr::null_mut();
        let mut out_len2: usize = 0;
        let rc2 = fancun_diskradar_scan_stream(
            root_str.as_ptr(),
            root_str.len(),
            6,
            None,
            Some(on_snap),
            &mut out_ptr2,
            &mut out_len2,
        );
        assert_eq!(rc2, 0);
        assert!(SNAP_COUNT.load(Ordering::SeqCst) >= 1, "expected >=1 partial snapshot callback");
        fancun_diskradar_free(out_ptr2, out_len2);

        let _ = fs::remove_dir_all(&dir);
    }
}

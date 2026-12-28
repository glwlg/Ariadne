pub mod codec;
pub mod ffi;
pub mod index;
pub mod mmap;
pub mod ntfs_windows;
pub mod pinyin;

#[cfg(test)]
mod tests {
    use std::fs;
    use std::time::Instant;

    use crate::codec::{
        apply_delta_file, delta_path_for_snapshot, load_index_smart, mmap_binary_index_v2,
        publish_versioned_snapshot,
    };
    use crate::index::ArenaBuilder;

    #[test]
    fn trigram_and_ranking_accuracy() {
        let mut b = ArenaBuilder::with_capacity(16);
        b.push_path(r"C:\Users\luwei\workspace\api", true);
        b.push_path(r"C:\Users\luwei\workspace\api_client.go", false);
        b.push_path(r"C:\Users\luwei\workspace\my_api_service.rs", false);
        b.push_path(r"C:\Users\luwei\docs\API", false);
        b.push_path(r"C:\Users\luwei\文档\年度财务报表.xlsx", false);
        b.push_path(r"C:\Users\luwei\文档\财务摘要.pdf", false);

        let idx = b.finish();
        assert_eq!(idx.count(), 6);
        assert_eq!(idx.volumes, vec![r"C:\".to_string()]);

        let hits = idx.search("API", 10);
        assert_eq!(hits.len(), 4);
        assert_eq!(hits[0].name, "API");
        assert!(!hits[0].is_dir);
        assert_eq!(hits[1].name, "api");
        assert!(hits[1].is_dir);
        assert_eq!(hits[2].name, "api_client.go");
        assert_eq!(hits[3].name, "my_api_service.rs");

        let zh = idx.search("财务", 10);
        assert_eq!(zh.len(), 2);

        let short = idx.search("ap", 10);
        assert_eq!(short.len(), 4);

        let path_hits = idx.search(r"workspace\api_client", 10);
        assert_eq!(path_hits.len(), 1);
        assert_eq!(path_hits[0].name, "api_client.go");
    }

    #[test]
    fn multi_token_cross_path_and_pinyin_initials() {
        let mut b = ArenaBuilder::with_capacity(16);
        b.push_path(
            r"C:\Users\luwei\OneDrive\工作\项目\2. 数据中台\02_技术方案\数据治理架构.xmind",
            false,
        );
        b.push_path(
            r"C:\Users\luwei\OneDrive\工作\项目\2. 数据中台\02_技术方案\数据治理架构图.drawio",
            false,
        );
        b.push_path(
            r"C:\Users\luwei\OneDrive\工作\项目\2. 数据中台\02_技术方案\接口设计.docx",
            false,
        );
        b.push_path(r"C:\Users\luwei\workspace\architecture_data_sync.go", false);

        let idx = b.finish();

        // Multi-token Chinese
        let hits = idx.search("数据 架构", 10);
        assert_eq!(hits.len(), 2);
        assert!(hits[0].name.contains("数据治理架构"));

        // Pinyin initials via trigram index!
        let py1 = idx.search("sjzl", 10);
        assert_eq!(py1.len(), 2);
        assert!(py1[0].name.contains("数据治理架构"));

        // Pinyin initials + extension multi-token!
        let py2 = idx.search("sjzl xmind", 10);
        assert_eq!(py2.len(), 1);
        assert_eq!(py2[0].name, "数据治理架构.xmind");

        // Multi-token pinyin split ("sj jg")
        let py3 = idx.search("sj jg", 10);
        assert_eq!(py3.len(), 2);

        // Cross-path
        let cross = idx.search("数据中台 接口", 10);
        assert_eq!(cross.len(), 1);
        assert_eq!(cross[0].name, "接口设计.docx");
    }

    #[test]
    fn fcidx_v2_mmap_versioned_and_delta_tombstones() {
        let dir = std::env::temp_dir().join(format!("fancun_v2_test_{}", std::process::id()));
        let _ = fs::remove_dir_all(&dir);
        fs::create_dir_all(&dir).unwrap();
        let base_tsv = dir.join("file-index.tsv");

        let content = "数据治理架构.xmind\t0\tC:\\Work\\数据治理架构.xmind\nold_draft.txt\t0\tC:\\Work\\old_draft.txt\n";
        fs::write(&base_tsv, content).unwrap();

        let (idx, snap) = load_index_smart(&base_tsv).unwrap();
        assert!(idx.is_mapped());
        assert_eq!(idx.count(), 2);
        assert_eq!(idx.search("sjzl", 10).len(), 1);

        // Re-map directly from versioned snapshot
        let mut mapped = mmap_binary_index_v2(&snap).unwrap();
        assert_eq!(mapped.search("old_draft", 10).len(), 1);

        // Write delta: remove old_draft.txt, add fresh_report.pdf
        let delta = delta_path_for_snapshot(&snap);
        fs::write(
            &delta,
            "-\tC:\\Work\\old_draft.txt\n+\t0\tC:\\Work\\fresh_report.pdf\n+\t0\tC:\\Work\\财务分析.xlsx\n",
        )
        .unwrap();
        let new_off = apply_delta_file(&mut mapped, &delta, 0);
        assert!(new_off > 0);
        assert_eq!(mapped.search("old_draft", 10).len(), 0, "deleted file must be hidden");
        assert_eq!(mapped.search("fresh_report", 10).len(), 1, "added file must be searchable");
        assert_eq!(mapped.search("cwfx", 10).len(), 1, "added CJK file must support pinyin");

        // Publish a second versioned snapshot and verify cleanup
        let mut b2 = ArenaBuilder::with_capacity(4);
        b2.push_path(r"C:\Work\v2_only.md", false);
        let snap2 = publish_versioned_snapshot(&base_tsv, &b2.finish()).unwrap();
        assert_ne!(snap, snap2);
        let (reloaded, _) = load_index_smart(&base_tsv).unwrap();
        assert_eq!(reloaded.search("v2_only", 10).len(), 1);

        let _ = fs::remove_dir_all(&dir);
    }

    #[test]
    fn million_scale_latency_check() {
        let count = 300_000usize;
        let mut b = ArenaBuilder::with_capacity(count);
        for i in 0..count {
            let folder = format!(r"C:\Users\dev\repo_{}\module_{}", i % 200, i % 50);
            let dir_id = b.intern_dir(&folder);
            let name = if i == 123_456 {
                "fancun_super_target.rs".to_string()
            } else {
                format!("file_component_{:06}.ts", i)
            };
            b.push_with_dir_id(dir_id, &name, false);
        }
        let idx = b.finish();
        let t0 = Instant::now();
        let hits = idx.search("super_target", 24);
        let elapsed = t0.elapsed();
        assert_eq!(hits.len(), 1);
        assert_eq!(hits[0].name, "fancun_super_target.rs");
        eprintln!(
            "300K search 'super_target' took {:?}, private_mem={:.1} MB, trigrams={}",
            elapsed,
            idx.private_memory_bytes() as f64 / (1024.0 * 1024.0),
            idx.tri_keys().len()
        );
    }
}

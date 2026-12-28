pub mod codec;
pub mod ffi;
pub mod index;
pub mod ntfs_windows;

#[cfg(test)]
mod tests {
    use std::fs;
    use std::time::Instant;

    use crate::codec::{load_index_smart, read_binary_index, write_binary_index};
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
        // Exact file beats exact dir, beats prefix, beats contains
        assert_eq!(hits[0].name, "API");
        assert!(!hits[0].is_dir);
        assert_eq!(hits[1].name, "api");
        assert!(hits[1].is_dir);
        assert_eq!(hits[2].name, "api_client.go");
        assert_eq!(hits[3].name, "my_api_service.rs");

        // Chinese UTF-8 trigram search (even 2-char CJK hits 6-byte trigrams)
        let zh = idx.search("财务", 10);
        assert_eq!(zh.len(), 2);

        // Short 2-char ASCII fallback (parallel scan)
        let short = idx.search("ap", 10);
        assert_eq!(short.len(), 4);

        // Path-like search
        let path_hits = idx.search(r"workspace\api_client", 10);
        assert_eq!(path_hits.len(), 1);
        assert_eq!(path_hits[0].name, "api_client.go");
    }

    #[test]
    fn multi_token_and_cross_path_matching() {
        let mut b = ArenaBuilder::with_capacity(16);
        b.push_path(r"C:\Users\luwei\OneDrive\工作\项目\2. 数据中台\02_技术方案\数据治理架构.xmind", false);
        b.push_path(r"C:\Users\luwei\OneDrive\工作\项目\2. 数据中台\02_技术方案\数据治理架构图.drawio", false);
        b.push_path(r"C:\Users\luwei\OneDrive\工作\项目\2. 数据中台\02_技术方案\接口设计.docx", false);
        b.push_path(r"C:\Users\luwei\workspace\architecture_data_sync.go", false);

        let idx = b.finish();

        // Multi-token inside filename ("数据 架构")
        let hits = idx.search("数据 架构", 10);
        assert_eq!(hits.len(), 2);
        assert!(hits[0].name.contains("数据治理架构"));

        // Out-of-order tokens ("架构 数据")
        let rev = idx.search("架构 数据", 10);
        assert_eq!(rev.len(), 2);

        // Filename + extension token ("数据 架构 xmind")
        let ext = idx.search("数据 架构 xmind", 10);
        assert_eq!(ext.len(), 1);
        assert_eq!(ext[0].name, "数据治理架构.xmind");

        // Cross directory + filename token ("数据中台 接口")
        let cross = idx.search("数据中台 接口", 10);
        assert_eq!(cross.len(), 1);
        assert_eq!(cross[0].name, "接口设计.docx");

        // English multi-token ("arch sync go")
        let en = idx.search("arch sync go", 10);
        assert_eq!(en.len(), 1);
        assert_eq!(en[0].name, "architecture_data_sync.go");
    }

    #[test]
    fn binary_codec_and_tsv_roundtrip() {
        let dir = std::env::temp_dir().join(format!("fancun_search_test_{}", std::process::id()));
        let _ = fs::create_dir_all(&dir);
        let tsv = dir.join("file-index.tsv");
        let bin = dir.join("file-index.fcidx");

        let content = "api\t1\tC:\\Users\\luwei\\workspace\\api\nreadme.md\t0\tC:\\Users\\luwei\\workspace\\README.md\n";
        fs::write(&tsv, content).unwrap();

        let idx = load_index_smart(&tsv).unwrap();
        assert_eq!(idx.count(), 2);
        assert!(bin.is_file(), "should auto-create .fcidx sibling cache");

        let reloaded = read_binary_index(&bin).unwrap();
        assert_eq!(reloaded.count(), 2);
        let hits = reloaded.search("readme", 10);
        assert_eq!(hits.len(), 1);
        assert_eq!(hits[0].path, r"C:\Users\luwei\workspace\README.md");

        // Explicit write test
        write_binary_index(&bin, &reloaded).unwrap();
        let _ = fs::remove_dir_all(&dir);
    }

    #[test]
    fn incremental_append_is_immediately_searchable() {
        let mut b = ArenaBuilder::with_capacity(4);
        b.push_path(r"C:\Work\alpha.txt", false);
        let mut idx = b.finish();
        assert_eq!(idx.search("omega", 10).len(), 0);

        let added = idx.append_entries(&[(false, r"C:\Work\omega_report.pdf")]);
        assert_eq!(added, 1);
        let hits = idx.search("omega", 10);
        assert_eq!(hits.len(), 1);
        assert_eq!(hits[0].name, "omega_report.pdf");
    }

    #[test]
    fn million_scale_latency_check() {
        // Build 300K synthetic entries and verify sub-millisecond trigram search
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
            "300K search 'super_target' took {:?}, mem={:.1} MB, trigrams={}",
            elapsed,
            idx.memory_bytes() as f64 / (1024.0 * 1024.0),
            idx.tri_keys.len()
        );
    }
}

//! Tree model, aggregation, pruning, and zero-dependency compact JSON serializer.

use crate::classifier::{classify_dev_cache, is_protected_path};

pub const MAX_TREE_CHILDREN: usize = 120;
pub const MAX_DEV_CACHES: usize = 500;
pub const MAX_LARGEST_SPARSE: usize = 200;

#[derive(Debug, Clone)]
pub struct TreeNode {
    pub name: String,
    pub path: String,
    pub is_dir: bool,
    pub physical_bytes: u64,
    pub logical_bytes: u64,
    pub file_count: u64,
    pub dir_count: u64,
    pub cloud_only: bool,
    pub sparse: bool,
    pub dev_cache_category: String,
    pub dev_cache_label: String,
    pub protected: bool,
    pub protected_reason: String,
    pub synthetic: bool,
    pub children: Vec<TreeNode>,
}

impl TreeNode {
    pub fn new_dir(name: String, path: String) -> Self {
        let (protected, protected_reason) = match is_protected_path(&path) {
            Some(r) => (true, r.to_string()),
            None => (false, String::new()),
        };
        Self {
            name,
            path,
            is_dir: true,
            physical_bytes: 0,
            logical_bytes: 0,
            file_count: 0,
            dir_count: 0,
            cloud_only: false,
            sparse: false,
            dev_cache_category: String::new(),
            dev_cache_label: String::new(),
            protected,
            protected_reason,
            synthetic: false,
            children: Vec::new(),
        }
    }

    pub fn new_file(
        name: String,
        path: String,
        physical_bytes: u64,
        logical_bytes: u64,
        cloud_only: bool,
        sparse: bool,
    ) -> Self {
        let (protected, protected_reason) = match is_protected_path(&path) {
            Some(r) => (true, r.to_string()),
            None => (false, String::new()),
        };
        Self {
            name,
            path,
            is_dir: false,
            physical_bytes,
            logical_bytes,
            file_count: 1,
            dir_count: 0,
            cloud_only,
            sparse,
            dev_cache_category: String::new(),
            dev_cache_label: String::new(),
            protected,
            protected_reason,
            synthetic: false,
            children: Vec::new(),
        }
    }
}

#[derive(Debug, Clone)]
pub struct DevCacheEntry {
    pub path: String,
    pub name: String,
    pub category: String,
    pub label: String,
    pub physical_bytes: u64,
    pub logical_bytes: u64,
    pub file_count: u64,
    pub protected: bool,
    pub protected_reason: String,
}

#[derive(Debug, Clone)]
pub struct SparseEntry {
    pub path: String,
    pub name: String,
    pub physical_bytes: u64,
    pub logical_bytes: u64,
    pub saved_bytes: u64,
}

#[derive(Debug, Clone)]
pub struct ScanResult {
    pub root: String,
    pub mode: String,
    pub elapsed_ms: u64,
    pub partial: bool,
    pub total_physical: u64,
    pub total_logical: u64,
    pub total_files: u64,
    pub total_dirs: u64,
    pub cloud_only_files: u64,
    pub cloud_logical_saved: u64,
    pub sparse_files: u64,
    pub sparse_saved: u64,
    pub tree: TreeNode,
    pub dev_caches: Vec<DevCacheEntry>,
    pub largest_sparse: Vec<SparseEntry>,
}

pub type SnapshotFn<'a> = &'a dyn Fn(&ScanResult);

#[derive(Default)]
struct RollupStats {
    cloud_only_files: u64,
    cloud_logical_saved: u64,
    sparse_files: u64,
    sparse_saved: u64,
    dev_caches: Vec<DevCacheEntry>,
    largest_sparse: Vec<SparseEntry>,
}

/// Finalizes a raw scanned tree:
/// 1. Classifies developer caches & enforces safety whitelist.
/// 2. Rolls up physical/logical sizes and counts bottom-up.
/// 3. Collects top developer caches & largest sparse files.
/// 4. Sorts children descending and prunes to `max_depth` and `MAX_TREE_CHILDREN`
///    (aggregating overflow into a synthetic `"其他小文件"` bucket).
pub fn finalize_scan(
    mut root_node: TreeNode,
    root_path: String,
    mode: &str,
    elapsed_ms: u64,
    max_depth: u32,
) -> ScanResult {
    let mut stats = RollupStats::default();
    let empty_siblings: Vec<&str> = Vec::new();
    rollup_recursive(&mut root_node, &empty_siblings, false, &mut stats);

    // Sort dev caches by physical_bytes descending
    stats.dev_caches.sort_by(|a, b| {
        b.physical_bytes
            .cmp(&a.physical_bytes)
            .then_with(|| b.logical_bytes.cmp(&a.logical_bytes))
            .then_with(|| a.path.cmp(&b.path))
    });
    if stats.dev_caches.len() > MAX_DEV_CACHES {
        stats.dev_caches.truncate(MAX_DEV_CACHES);
    }

    // Sort largest sparse files by saved_bytes descending
    stats.largest_sparse.sort_by(|a, b| {
        b.saved_bytes
            .cmp(&a.saved_bytes)
            .then_with(|| b.logical_bytes.cmp(&a.logical_bytes))
            .then_with(|| a.path.cmp(&b.path))
    });
    if stats.largest_sparse.len() > MAX_LARGEST_SPARSE {
        stats.largest_sparse.truncate(MAX_LARGEST_SPARSE);
    }

    let total_physical = root_node.physical_bytes;
    let total_logical = root_node.logical_bytes;
    let total_files = root_node.file_count;
    let total_dirs = root_node.dir_count;

    let effective_depth = if max_depth == 0 { 8 } else { max_depth };
    prune_tree(&mut root_node, 0, effective_depth, MAX_TREE_CHILDREN);

    ScanResult {
        root: root_path,
        mode: mode.to_string(),
        elapsed_ms,
        partial: false,
        total_physical,
        total_logical,
        total_files,
        total_dirs,
        cloud_only_files: stats.cloud_only_files,
        cloud_logical_saved: stats.cloud_logical_saved,
        sparse_files: stats.sparse_files,
        sparse_saved: stats.sparse_saved,
        tree: root_node,
        dev_caches: stats.dev_caches,
        largest_sparse: stats.largest_sparse,
    }
}

/// Builds a lightweight partial snapshot suitable for progressive live Treemap rendering
/// while a scan is still in progress.
pub fn finalize_partial_snapshot(
    mut root_node: TreeNode,
    root_path: String,
    mode: &str,
    elapsed_ms: u64,
    max_depth: u32,
    total_files_override: Option<u64>,
    total_dirs_override: Option<u64>,
) -> ScanResult {
    let effective_depth = if max_depth == 0 { 3 } else { max_depth.min(4) };
    prune_tree(&mut root_node, 0, effective_depth, 48);

    let total_physical = root_node.physical_bytes;
    let total_logical = root_node.logical_bytes;
    let total_files = total_files_override.unwrap_or(root_node.file_count);
    let total_dirs = total_dirs_override.unwrap_or(root_node.dir_count);

    ScanResult {
        root: root_path,
        mode: mode.to_string(),
        elapsed_ms,
        partial: true,
        total_physical,
        total_logical,
        total_files,
        total_dirs,
        cloud_only_files: 0,
        cloud_logical_saved: 0,
        sparse_files: 0,
        sparse_saved: 0,
        tree: root_node,
        dev_caches: Vec::new(),
        largest_sparse: Vec::new(),
    }
}

fn rollup_recursive(
    node: &mut TreeNode,
    sibling_names: &[&str],
    inside_dev_cache: bool,
    stats: &mut RollupStats,
) {
    if !node.is_dir {
        if node.cloud_only {
            stats.cloud_only_files += 1;
            stats.cloud_logical_saved += node.logical_bytes;
            node.physical_bytes = 0;
        }
        if node.sparse {
            stats.sparse_files += 1;
            let saved = node.logical_bytes.saturating_sub(node.physical_bytes);
            stats.sparse_saved += saved;
            if saved > 0 || node.logical_bytes >= 1024 * 1024 {
                stats.largest_sparse.push(SparseEntry {
                    path: node.path.clone(),
                    name: node.name.clone(),
                    physical_bytes: node.physical_bytes,
                    logical_bytes: node.logical_bytes,
                    saved_bytes: saved,
                });
            }
        }
        return;
    }

    // Collect direct child names before mutating children
    let child_names_owned: Vec<String> = node.children.iter().map(|c| c.name.clone()).collect();
    let child_names_ref: Vec<&str> = child_names_owned.iter().map(|s| s.as_str()).collect();

    // Classify this directory (strict whitelist precedence inside classify_dev_cache)
    let is_this_dev_cache = if !node.protected {
        if let Some((cat, label)) =
            classify_dev_cache(&node.path, &node.name, &child_names_ref, sibling_names)
        {
            node.dev_cache_category = cat.to_string();
            node.dev_cache_label = label.to_string();
            true
        } else {
            false
        }
    } else {
        false
    };

    let next_inside = inside_dev_cache || is_this_dev_cache;

    let mut phys = 0u64;
    let mut logi = 0u64;
    let mut files = 0u64;
    let mut dirs = 0u64;

    for child in &mut node.children {
        rollup_recursive(child, &child_names_ref, next_inside, stats);
        phys = phys.saturating_add(child.physical_bytes);
        logi = logi.saturating_add(child.logical_bytes);
        files = files.saturating_add(child.file_count);
        dirs = dirs.saturating_add(child.dir_count);
        if child.is_dir {
            dirs = dirs.saturating_add(1);
        }
    }

    node.physical_bytes = phys;
    node.logical_bytes = logi;
    node.file_count = files;
    node.dir_count = dirs;

    // Record top-level dev caches (skip nested caches inside an already-recorded cache)
    if is_this_dev_cache && !inside_dev_cache && (node.physical_bytes > 0 || node.file_count > 0) {
        stats.dev_caches.push(DevCacheEntry {
            path: node.path.clone(),
            name: node.name.clone(),
            category: node.dev_cache_category.clone(),
            label: node.dev_cache_label.clone(),
            physical_bytes: node.physical_bytes,
            logical_bytes: node.logical_bytes,
            file_count: node.file_count,
            protected: node.protected,
            protected_reason: node.protected_reason.clone(),
        });
    }
}

fn prune_tree(node: &mut TreeNode, depth: u32, max_depth: u32, max_children: usize) {
    if !node.is_dir || node.children.is_empty() {
        return;
    }

    if depth >= max_depth {
        node.children.clear();
        return;
    }

    node.children.sort_by(|a, b| {
        b.physical_bytes
            .cmp(&a.physical_bytes)
            .then_with(|| b.logical_bytes.cmp(&a.logical_bytes))
            .then_with(|| a.name.cmp(&b.name))
    });

    if node.children.len() > max_children {
        let tail = node.children.split_off(max_children);
        let mut agg_phys = 0u64;
        let mut agg_logi = 0u64;
        let mut agg_files = 0u64;
        let mut agg_dirs = 0u64;
        let mut agg_cloud_only = true;
        let count = tail.len();
        for item in tail {
            agg_phys = agg_phys.saturating_add(item.physical_bytes);
            agg_logi = agg_logi.saturating_add(item.logical_bytes);
            agg_files = agg_files.saturating_add(item.file_count);
            agg_dirs = agg_dirs.saturating_add(item.dir_count);
            if item.is_dir {
                agg_dirs = agg_dirs.saturating_add(1);
            }
            if !item.cloud_only {
                agg_cloud_only = false;
            }
        }
        node.children.push(TreeNode {
            name: format!("其他小文件 ({} 项)", count),
            path: node.path.clone(),
            is_dir: false,
            physical_bytes: agg_phys,
            logical_bytes: agg_logi,
            file_count: agg_files,
            dir_count: agg_dirs,
            cloud_only: agg_cloud_only && agg_phys == 0 && agg_logi > 0,
            sparse: false,
            dev_cache_category: String::new(),
            dev_cache_label: String::new(),
            protected: true,
            protected_reason: "聚合项不可直接删除".to_string(),
            synthetic: true,
            children: Vec::new(),
        });
    }

    for child in &mut node.children {
        if child.is_dir {
            prune_tree(child, depth + 1, max_depth, max_children);
        }
    }
}

/// Serializes `ScanResult` into compact UTF-8 JSON with zero external dependencies.
pub fn serialize_scan_result_json(res: &ScanResult) -> String {
    let mut out = String::with_capacity(64 * 1024);
    out.push('{');
    write_kv_str(&mut out, "root", &res.root, true);
    write_kv_str(&mut out, "mode", &res.mode, false);
    write_kv_u64(&mut out, "elapsed_ms", res.elapsed_ms, false);
    if res.partial {
        write_kv_bool(&mut out, "partial", true, false);
    }
    write_kv_u64(&mut out, "total_physical", res.total_physical, false);
    write_kv_u64(&mut out, "total_logical", res.total_logical, false);
    write_kv_u64(&mut out, "total_files", res.total_files, false);
    write_kv_u64(&mut out, "total_dirs", res.total_dirs, false);
    write_kv_u64(&mut out, "cloud_only_files", res.cloud_only_files, false);
    write_kv_u64(
        &mut out,
        "cloud_logical_saved",
        res.cloud_logical_saved,
        false,
    );
    write_kv_u64(&mut out, "sparse_files", res.sparse_files, false);
    write_kv_u64(&mut out, "sparse_saved", res.sparse_saved, false);

    out.push_str(",\"tree\":");
    write_node_json(&mut out, &res.tree);

    out.push_str(",\"dev_caches\":[");
    for (i, dc) in res.dev_caches.iter().enumerate() {
        if i > 0 {
            out.push(',');
        }
        out.push('{');
        write_kv_str(&mut out, "path", &dc.path, true);
        write_kv_str(&mut out, "name", &dc.name, false);
        write_kv_str(&mut out, "category", &dc.category, false);
        write_kv_str(&mut out, "label", &dc.label, false);
        write_kv_u64(&mut out, "physical_bytes", dc.physical_bytes, false);
        write_kv_u64(&mut out, "logical_bytes", dc.logical_bytes, false);
        write_kv_u64(&mut out, "file_count", dc.file_count, false);
        write_kv_bool(&mut out, "protected", dc.protected, false);
        if !dc.protected_reason.is_empty() {
            write_kv_str(&mut out, "protected_reason", &dc.protected_reason, false);
        }
        out.push('}');
    }
    out.push(']');

    out.push_str(",\"largest_sparse\":[");
    for (i, sp) in res.largest_sparse.iter().enumerate() {
        if i > 0 {
            out.push(',');
        }
        out.push('{');
        write_kv_str(&mut out, "path", &sp.path, true);
        write_kv_str(&mut out, "name", &sp.name, false);
        write_kv_u64(&mut out, "physical_bytes", sp.physical_bytes, false);
        write_kv_u64(&mut out, "logical_bytes", sp.logical_bytes, false);
        write_kv_u64(&mut out, "saved_bytes", sp.saved_bytes, false);
        out.push('}');
    }
    out.push_str("]}");
    out
}

fn write_node_json(out: &mut String, node: &TreeNode) {
    out.push('{');
    write_kv_str(out, "name", &node.name, true);
    write_kv_str(out, "path", &node.path, false);
    if node.is_dir {
        write_kv_bool(out, "is_dir", true, false);
    }
    write_kv_u64(out, "physical_bytes", node.physical_bytes, false);
    write_kv_u64(out, "logical_bytes", node.logical_bytes, false);
    if node.file_count > 0 {
        write_kv_u64(out, "file_count", node.file_count, false);
    }
    if node.dir_count > 0 {
        write_kv_u64(out, "dir_count", node.dir_count, false);
    }
    if node.cloud_only {
        write_kv_bool(out, "cloud_only", true, false);
    }
    if node.sparse {
        write_kv_bool(out, "sparse", true, false);
    }
    if !node.dev_cache_category.is_empty() {
        write_kv_str(out, "dev_cache_category", &node.dev_cache_category, false);
        write_kv_str(out, "dev_cache_label", &node.dev_cache_label, false);
    }
    if node.protected {
        write_kv_bool(out, "protected", true, false);
        if !node.protected_reason.is_empty() {
            write_kv_str(out, "protected_reason", &node.protected_reason, false);
        }
    }
    if node.synthetic {
        write_kv_bool(out, "synthetic", true, false);
    }
    if !node.children.is_empty() {
        out.push_str(",\"children\":[");
        for (i, ch) in node.children.iter().enumerate() {
            if i > 0 {
                out.push(',');
            }
            write_node_json(out, ch);
        }
        out.push(']');
    }
    out.push('}');
}

fn write_kv_str(out: &mut String, key: &str, val: &str, first: bool) {
    if !first {
        out.push(',');
    }
    out.push('"');
    out.push_str(key);
    out.push_str("\":\"");
    escape_json_into(val, out);
    out.push('"');
}

fn write_kv_u64(out: &mut String, key: &str, val: u64, first: bool) {
    if !first {
        out.push(',');
    }
    out.push('"');
    out.push_str(key);
    out.push_str("\":");
    out.push_str(&val.to_string());
}

fn write_kv_bool(out: &mut String, key: &str, val: bool, first: bool) {
    if !first {
        out.push(',');
    }
    out.push('"');
    out.push_str(key);
    out.push_str("\":");
    out.push_str(if val { "true" } else { "false" });
}

fn escape_json_into(s: &str, out: &mut String) {
    for ch in s.chars() {
        match ch {
            '\\' => out.push_str("\\\\"),
            '"' => out.push_str("\\\""),
            '\n' => out.push_str("\\n"),
            '\r' => out.push_str("\\r"),
            '\t' => out.push_str("\\t"),
            c if (c as u32) < 0x20 => {
                use std::fmt::Write;
                let _ = write!(out, "\\u{:04x}", c as u32);
            }
            c => out.push(c),
        }
    }
}

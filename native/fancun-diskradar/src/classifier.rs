//! Cloud-drive attribute immunity, sparse/compressed file classification,
//! developer cache clustering, and hardcoded safety whitelist.

// Win32 file attribute flags
pub const FILE_ATTRIBUTE_DIRECTORY: u32 = 0x0000_0010;
pub const FILE_ATTRIBUTE_SPARSE_FILE: u32 = 0x0000_0200;
pub const FILE_ATTRIBUTE_REPARSE_POINT: u32 = 0x0000_0400;
pub const FILE_ATTRIBUTE_COMPRESSED: u32 = 0x0000_0800;
pub const FILE_ATTRIBUTE_OFFLINE: u32 = 0x0000_1000;
pub const FILE_ATTRIBUTE_RECALL_ON_OPEN: u32 = 0x0004_0000;
pub const FILE_ATTRIBUTE_PINNED: u32 = 0x0008_0000;
pub const FILE_ATTRIBUTE_UNPINNED: u32 = 0x0010_0000;
pub const FILE_ATTRIBUTE_RECALL_ON_DATA_ACCESS: u32 = 0x0040_0000;

// Cloud Filter & OneDrive reparse tags
pub const IO_REPARSE_TAG_ONEDRIVE: u32 = 0x8000_001A;
pub const IO_REPARSE_TAG_CLOUD: u32 = 0x9000_001A;
pub const IO_REPARSE_TAG_CLOUD_MASK: u32 = 0xFFFF_0FFF;

/// Returns true if `tag` is a Windows Cloud Filter (`IO_REPARSE_TAG_CLOUD*`)
/// or OneDrive placeholder reparse tag.
#[inline]
pub fn is_cloud_reparse_tag(tag: u32) -> bool {
    if tag == 0 {
        return false;
    }
    if tag == IO_REPARSE_TAG_ONEDRIVE {
        return true;
    }
    if (tag & IO_REPARSE_TAG_CLOUD_MASK) == IO_REPARSE_TAG_CLOUD {
        return true;
    }
    // Broader Cloud Filter family: high word 0x9000 or 0x8000 with low byte 0x1A
    let hi = tag & 0xFFFF_0000;
    let lo = tag & 0x0000_00FF;
    (hi == 0x9000_0000 || hi == 0x8000_0000) && lo == 0x1A
}

/// Cloud-Drive Immunity check: returns true if the file is a cloud-only
/// placeholder whose content is not physically stored on local disk.
///
/// Callers MUST NOT open or read such files (`CreateFileW` / `ReadFile` /
/// `GetCompressedFileSizeW`) so cloud sync clients are never triggered to
/// hydrate/download them.
#[inline]
pub fn is_cloud_only_attributes(attrs: u32, reparse_tag: u32) -> bool {
    // Explicit offline or recall-on-access flags ALWAYS indicate cloud-only content.
    if (attrs
        & (FILE_ATTRIBUTE_OFFLINE
            | FILE_ATTRIBUTE_RECALL_ON_OPEN
            | FILE_ATTRIBUTE_RECALL_ON_DATA_ACCESS))
        != 0
    {
        return true;
    }
    let pinned = (attrs & FILE_ATTRIBUTE_PINNED) != 0;
    let unpinned = (attrs & FILE_ATTRIBUTE_UNPINNED) != 0;
    if unpinned && !pinned {
        return true;
    }
    if (attrs & FILE_ATTRIBUTE_REPARSE_POINT) != 0 && is_cloud_reparse_tag(reparse_tag) && !pinned {
        return true;
    }
    false
}

/// Returns true if a non-cloud file may have a physical size different from
/// its logical size (NTFS sparse, NTFS compressed, or virtual disk image).
#[inline]
pub fn should_query_compressed_size(attrs: u32, name: &str) -> bool {
    if (attrs & (FILE_ATTRIBUTE_SPARSE_FILE | FILE_ATTRIBUTE_COMPRESSED)) != 0 {
        return true;
    }
    has_virtual_disk_ext(name)
}

#[inline]
pub fn has_virtual_disk_ext(name: &str) -> bool {
    let Some(dot) = name.rfind('.') else {
        return false;
    };
    let ext = &name[dot..];
    ext.eq_ignore_ascii_case(".vhdx")
        || ext.eq_ignore_ascii_case(".vhd")
        || ext.eq_ignore_ascii_case(".vmdk")
        || ext.eq_ignore_ascii_case(".qcow2")
        || ext.eq_ignore_ascii_case(".img")
}

/// Determines whether a file should be marked as sparse in scan results.
#[inline]
pub fn is_sparse_file(attrs: u32, logical_bytes: u64, physical_bytes: u64, cloud_only: bool) -> bool {
    if cloud_only {
        return false;
    }
    if (attrs & FILE_ATTRIBUTE_SPARSE_FILE) != 0 {
        return true;
    }
    logical_bytes > 0 && physical_bytes < logical_bytes
}

/// Normalizes a path to lowercase with `\` separators and no trailing separator
/// (except drive root `x:\`).
pub fn normalize_path_lower(path: &str) -> String {
    let mut s = path.trim().replace('/', "\\").to_ascii_lowercase();
    while s.len() > 3 && s.ends_with('\\') {
        s.pop();
    }
    if s.len() == 2 && s.as_bytes()[1] == b':' {
        s.push('\\');
    }
    s
}

/// Returns true if `norm` (lowercase backslash path) resides on the Windows system drive
/// (matching `%SystemDrive%`, defaulting to `C:`), or is a drive-less POSIX path.
fn is_system_drive(norm: &str) -> bool {
    let bytes = norm.as_bytes();
    if bytes.len() >= 2 && bytes[0].is_ascii_alphabetic() && bytes[1] == b':' {
        let sys_letter = std::env::var("SystemDrive")
            .or_else(|_| std::env::var("SYSTEMDRIVE"))
            .ok()
            .and_then(|v| {
                let trimmed = v.trim();
                let b = trimmed.as_bytes();
                if b.len() >= 2 && b[0].is_ascii_alphabetic() && b[1] == b':' {
                    Some(b[0].to_ascii_lowercase())
                } else {
                    None
                }
            })
            .unwrap_or(b'c');
        return bytes[0].to_ascii_lowercase() == sys_letter;
    }
    true
}

/// Hardcoded Safety Whitelist.
///
/// Any path matched here is strictly protected (`protected = true`), MUST NEVER
/// be flagged as a cleanable developer cache, and MUST be refused by deletion.
///
/// Returns `Some(reason)` when protected, `None` otherwise.
pub fn is_protected_path(path: &str) -> Option<&'static str> {
    let norm = normalize_path_lower(path);
    if norm.is_empty() || norm == "\\" {
        return Some("系统根目录");
    }

    // Drive root like "c:\"
    let bytes = norm.as_bytes();
    if bytes.len() == 3 && bytes[0].is_ascii_alphabetic() && bytes[1] == b':' && bytes[2] == b'\\' {
        return Some("磁盘卷根目录");
    }

    let on_sys_drive = is_system_drive(&norm);

    // Strip leading drive prefix ("c:") for path-segment matching
    let rest = if bytes.len() >= 2 && bytes[0].is_ascii_alphabetic() && bytes[1] == b':' {
        &norm[2..]
    } else {
        norm.as_str()
    };
    let trimmed = rest.trim_start_matches('\\');
    if trimmed.is_empty() {
        return Some("系统根目录");
    }

    let segments: Vec<&str> = trimmed.split('\\').filter(|s| !s.is_empty()).collect();
    if segments.is_empty() {
        return Some("系统根目录");
    }

    // Volume-wide reserved OS metadata directories (protected on every drive)
    let first = segments[0];
    match first {
        "$recycle.bin" | "system volume information" => return Some("系统保留目录"),
        _ => {}
    }

    // OS installation directories & user profile root: ONLY protected on the system drive (C:\)
    if on_sys_drive {
        match first {
            "windows" => return Some("Windows 系统目录"),
            "program files" | "program files (x86)" => return Some("系统程序目录"),
            "programdata" => return Some("系统 ProgramData 目录"),
            "users" if segments.len() <= 2 => return Some("用户主目录"),
            _ => {}
        }
    }

    // Specifically protect AppData\Roaming\uv (while allowing AppData\Local\uv\cache!)
    if contains_subseq(&segments, &["appdata", "roaming", "uv"])
        || contains_subseq(&segments, &["roaming", "uv"])
    {
        return Some("uv 配置目录 (Roaming\\uv)");
    }

    // Protect Fancun user data directory (AppData\Roaming\Fancun / Ariadne)
    if contains_subseq(&segments, &["appdata", "roaming", "fancun"])
        || contains_subseq(&segments, &["appdata", "roaming", "ariadne"])
    {
        return Some("应用配置数据目录");
    }

    // Protect WinGet directories
    if contains_subseq(&segments, &["appdata", "local", "microsoft", "winget"]) {
        return Some("WinGet 包管理目录");
    }
    for (i, seg) in segments.iter().enumerate() {
        if *seg == "winget" {
            return Some("WinGet 包管理目录");
        }
        if *seg == "packages"
            && i + 1 < segments.len()
            && segments[i + 1].starts_with("microsoft.desktopappinstaller")
        {
            return Some("WinGet 包管理目录");
        }
        if seg.starts_with("microsoft.desktopappinstaller") {
            return Some("WinGet 包管理目录");
        }
    }

    // Protect sensitive VCS, SSH, GPG, and config directories/files
    for seg in &segments {
        match *seg {
            ".git" | ".ssh" | ".gnupg" => return Some("版本控制或安全密钥目录"),
            ".config" | "config" | "configs" => return Some("配置目录"),
            "config.json" => return Some("配置文件"),
            _ => {
                if seg.ends_with(".config") {
                    return Some("配置文件");
                }
            }
        }
    }

    None
}

fn contains_subseq(haystack: &[&str], needle: &[&str]) -> bool {
    if needle.is_empty() || haystack.len() < needle.len() {
        return false;
    }
    haystack.windows(needle.len()).any(|w| w == needle)
}

/// Classifies a directory as a developer cache if applicable.
///
/// Safety Whitelist takes STRICT precedence: protected paths ALWAYS return `None`.
/// Returns `Some((category_id, display_label))`.
pub fn classify_dev_cache(
    path: &str,
    name: &str,
    child_names: &[&str],
    sibling_names: &[&str],
) -> Option<(&'static str, &'static str)> {
    if is_protected_path(path).is_some() {
        return None;
    }

    let norm = normalize_path_lower(path);
    let lower_name = name.trim().to_ascii_lowercase();
    if lower_name.is_empty() {
        return None;
    }

    // 1. node_modules
    if lower_name == "node_modules" {
        return Some(("node_modules", "Node 依赖 (node_modules)"));
    }

    // 2. Old app upgrade backups: *.previous-*
    if lower_name.contains(".previous-") {
        return Some(("app_backup", "旧版升级备份 (*.previous-*)"));
    }

    // 3. uv\cache (AppData\Local\uv\cache, etc. — Roaming\uv already rejected above!)
    if norm.ends_with("\\uv\\cache") || norm.ends_with("\\uv-cache") {
        return Some(("uv_cache", "uv 包缓存"));
    }

    // 4. cargo\target, .cargo\target, or Rust project target dir
    if norm.ends_with("\\cargo\\target") || norm.ends_with("\\.cargo\\target") {
        return Some(("cargo_target", "Cargo 构建缓存"));
    }
    if lower_name == "target" {
        let has_cargo_marker = child_names.iter().any(|c| {
            c.eq_ignore_ascii_case(".rustc_info.json") || c.eq_ignore_ascii_case("CACHEDIR.TAG")
        });
        let has_sibling_cargo = sibling_names
            .iter()
            .any(|s| s.eq_ignore_ascii_case("Cargo.toml"));
        if has_cargo_marker || has_sibling_cargo {
            return Some(("cargo_target", "Cargo 构建缓存"));
        }
    }

    // 5. Go module/build cache
    if norm.ends_with("\\go\\pkg\\mod\\cache") || lower_name == "go-build" {
        return Some(("go_cache", "Go 构建与模块缓存"));
    }

    // 6. Gradle caches
    if norm.ends_with("\\.gradle\\caches") {
        return Some(("gradle_cache", "Gradle 缓存"));
    }

    // 7. Python caches
    if norm.ends_with("\\pip\\cache")
        || lower_name == "__pycache__"
        || lower_name == ".pytest_cache"
        || lower_name == ".ruff_cache"
        || lower_name == ".mypy_cache"
    {
        return Some(("python_cache", "Python 缓存"));
    }

    // 8. Frontend build caches/outputs
    if lower_name == ".next" || lower_name == ".nuxt" {
        return Some(("frontend_build", "前端框架构建缓存"));
    }
    if (lower_name == "dist" || lower_name == "build")
        && sibling_names
            .iter()
            .any(|s| s.eq_ignore_ascii_case("package.json"))
    {
        return Some(("frontend_build", "前端构建产物"));
    }

    // 9. .NET bin / obj with sibling *.csproj / *.fsproj
    if (lower_name == "bin" || lower_name == "obj")
        && sibling_names.iter().any(|s| {
            let l = s.to_ascii_lowercase();
            l.ends_with(".csproj") || l.ends_with(".fsproj")
        })
    {
        return Some(("dotnet_build", ".NET 构建产物"));
    }

    // 10. Package manager caches
    if lower_name == "npm-cache"
        || lower_name == "pnpm-store"
        || lower_name == ".pnpm-store"
        || norm.ends_with("\\yarn\\cache")
        || norm.ends_with("\\nuget\\packages")
        || norm.ends_with("\\.nuget\\packages")
    {
        return Some(("pkg_cache", "包管理器缓存"));
    }

    None
}

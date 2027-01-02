use serde::Serialize;
use std::ffi::{CStr, CString};
use std::os::raw::c_char;
use std::path::Path;
use std::slice;

#[derive(Serialize)]
struct ParseResult {
    ok: bool,
    #[serde(skip_serializing_if = "String::is_empty")]
    format: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    markdown: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    error_kind: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    error: String,
    #[serde(skip_serializing_if = "Vec::is_empty")]
    needs_ocr_pages: Vec<u32>,
    #[serde(skip_serializing_if = "is_zero")]
    page_count: u32,
}

fn is_zero(v: &u32) -> bool {
    *v == 0
}

fn format_name(fmt: anydoc::Format) -> &'static str {
    match fmt {
        anydoc::Format::Doc => "doc",
        anydoc::Format::Docx => "docx",
        anydoc::Format::Odt => "odt",
        anydoc::Format::Pdf => "pdf",
        anydoc::Format::Ppt => "ppt",
        anydoc::Format::Pptx => "pptx",
        anydoc::Format::Rtf => "rtf",
        anydoc::Format::Epub => "epub",
        anydoc::Format::Excel => "excel",
        anydoc::Format::Ods => "ods",
        anydoc::Format::Odp => "odp",
        anydoc::Format::Csv => "csv",
    }
}

fn parse_bytes_internal(bytes: &[u8], file_name: &str) -> ParseResult {
    let detected = anydoc::Format::from_bytes(bytes).or_else(|| {
        if file_name.is_empty() {
            None
        } else {
            anydoc::Format::from_path(Path::new(file_name))
        }
    });
    let fmt_str = detected.map(format_name).unwrap_or("").to_string();

    match anydoc::to_markdown_bytes(bytes, detected) {
        Ok(md) => ParseResult {
            ok: true,
            format: fmt_str,
            markdown: md,
            error_kind: String::new(),
            error: String::new(),
            needs_ocr_pages: Vec::new(),
            page_count: 0,
        },
        Err(err) => {
            let (kind, pages, page_count) = match &err {
                anydoc::ConvertError::NeedsOcr { pages, page_count } => {
                    ("needs_ocr".to_string(), pages.clone(), *page_count)
                }
                anydoc::ConvertError::Encrypted => ("encrypted".to_string(), Vec::new(), 0),
                anydoc::ConvertError::Unsupported(_) => ("unsupported".to_string(), Vec::new(), 0),
                anydoc::ConvertError::Malformed { .. } => ("malformed".to_string(), Vec::new(), 0),
                anydoc::ConvertError::ResourceLimit { .. } => {
                    ("resource_limit".to_string(), Vec::new(), 0)
                }
                anydoc::ConvertError::MissingPart { .. } => {
                    ("missing_part".to_string(), Vec::new(), 0)
                }
                _ => ("error".to_string(), Vec::new(), 0),
            };
            ParseResult {
                ok: false,
                format: fmt_str,
                markdown: String::new(),
                error_kind: kind,
                error: err.to_string(),
                needs_ocr_pages: pages,
                page_count,
            }
        }
    }
}

fn into_c_json(res: &ParseResult) -> *mut c_char {
    let json = serde_json::to_string(res).unwrap_or_else(|e| {
        format!(
            r#"{{"ok":false,"error_kind":"serialize","error":{}}}"#,
            serde_json::to_string(&e.to_string()).unwrap_or_else(|_| "\"json error\"".to_string())
        )
    });
    match CString::new(json) {
        Ok(cs) => cs.into_raw(),
        Err(_) => CString::new(r#"{"ok":false,"error_kind":"nul","error":"nul byte in json"}"#)
            .unwrap()
            .into_raw(),
    }
}

/// Parse document bytes (PDF, DOC, XLS, PPT, DOCX, XLSX, PPTX, RTF, ODT, ODS, ODP, EPUB, CSV)
/// into GitHub-Flavored Markdown JSON. Caller must free returned pointer via `fancun_docparse_free`.
#[no_mangle]
pub unsafe extern "C" fn fancun_docparse_bytes(
    data: *const u8,
    len: usize,
    file_name_utf8: *const c_char,
) -> *mut c_char {
    if data.is_null() || len == 0 {
        return into_c_json(&ParseResult {
            ok: false,
            format: String::new(),
            markdown: String::new(),
            error_kind: "empty".to_string(),
            error: "empty input".to_string(),
            needs_ocr_pages: Vec::new(),
            page_count: 0,
        });
    }
    let bytes = slice::from_raw_parts(data, len);
    let file_name = if file_name_utf8.is_null() {
        ""
    } else {
        CStr::from_ptr(file_name_utf8).to_str().unwrap_or("")
    };
    let result = std::panic::catch_unwind(|| parse_bytes_internal(bytes, file_name))
        .unwrap_or_else(|_| ParseResult {
            ok: false,
            format: String::new(),
            markdown: String::new(),
            error_kind: "panic".to_string(),
            error: "native docparse panicked".to_string(),
            needs_ocr_pages: Vec::new(),
            page_count: 0,
        });
    into_c_json(&result)
}

/// Free a JSON string previously returned by `fancun_docparse_bytes`.
#[no_mangle]
pub unsafe extern "C" fn fancun_docparse_free(ptr: *mut c_char) {
    if !ptr.is_null() {
        let _ = CString::from_raw(ptr);
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn parses_csv_and_rtf_to_markdown() {
        let csv_res = parse_bytes_internal(b"name,score\nalice,98\n", "scores.csv");
        assert!(csv_res.ok, "csv failed: {}", csv_res.error);
        assert_eq!(csv_res.format, "csv");
        assert!(csv_res.markdown.contains("alice"));

        let rtf_res = parse_bytes_internal(br"{\rtf1\ansi Hello Anydoc!}", "note.rtf");
        assert!(rtf_res.ok, "rtf failed: {}", rtf_res.error);
        assert_eq!(rtf_res.format, "rtf");
        assert!(rtf_res.markdown.contains("Hello Anydoc!"));
    }
}

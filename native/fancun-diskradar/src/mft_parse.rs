//! Pure-Rust NTFS MFT binary record parser:
//! - Safe USA (Update Sequence Array) fixup application
//! - Non-resident `$DATA` mapping-pairs (data run) decoder
//! - `$STANDARD_INFORMATION`, `$FILE_NAME`, `$DATA` (physical allocated/compressed vs logical),
//!   and `$REPARSE_POINT` attribute extraction
//!
//! Kept platform-independent so all NTFS binary parsing logic is unit-tested under Linux CI as well!

pub const ATTR_STANDARD_INFORMATION: u32 = 0x10;
pub const ATTR_ATTRIBUTE_LIST: u32 = 0x20;
pub const ATTR_FILE_NAME: u32 = 0x30;
pub const ATTR_DATA: u32 = 0x80;
pub const ATTR_REPARSE_POINT: u32 = 0xC0;
pub const ATTR_END_MARKER: u32 = 0xFFFF_FFFF;

pub const MFT_FLAG_IN_USE: u16 = 0x0001;
pub const MFT_FLAG_DIRECTORY: u16 = 0x0002;

pub const NTFS_ROOT_FRN: u64 = 5;

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct DataRun {
    pub lcn: i64,
    pub cluster_count: u64,
}

#[derive(Debug, Clone, Default)]
pub struct ParsedMftRecord {
    pub frn: u64,
    pub base_frn: u64,
    pub is_dir: bool,
    pub parent_frn: u64,
    pub name: String,
    pub name_namespace: u8,
    pub std_attrs: u32,
    pub fn_attrs: u32,
    pub reparse_tag: u32,
    pub logical_bytes: u64,
    pub physical_bytes: u64,
    pub has_unnamed_data: bool,
    pub data_runs: Vec<DataRun>,
    pub has_attribute_list: bool,
}

/// Safely applies the NTFS Update Sequence Array (USA) fixup in-place on a single MFT record buffer.
/// Returns `Ok(())` on valid fixup, `Err(())` if bounds or USN mismatch indicate a torn/invalid record.
pub fn apply_usa_fixup(record: &mut [u8], bytes_per_sector: usize) -> Result<(), ()> {
    if record.len() < 48 || bytes_per_sector == 0 || !record.len().is_multiple_of(bytes_per_sector)
    {
        return Err(());
    }
    if &record[0..4] != b"FILE" {
        return Err(());
    }
    let usa_off = u16::from_le_bytes([record[4], record[5]]) as usize;
    let usa_cnt = u16::from_le_bytes([record[6], record[7]]) as usize;
    if usa_cnt < 2 {
        return Err(());
    }
    let usa_end = usa_off.checked_add(usa_cnt * 2).ok_or(())?;
    if usa_end > record.len() {
        return Err(());
    }
    let sectors_covered = usa_cnt - 1;
    if sectors_covered * bytes_per_sector > record.len() {
        return Err(());
    }

    let usn0 = record[usa_off];
    let usn1 = record[usa_off + 1];

    for i in 0..sectors_covered {
        let tail = (i + 1) * bytes_per_sector - 2;
        if record[tail] != usn0 || record[tail + 1] != usn1 {
            return Err(());
        }
        let repl_off = usa_off + 2 + i * 2;
        record[tail] = record[repl_off];
        record[tail + 1] = record[repl_off + 1];
    }
    Ok(())
}

/// Decodes NTFS non-resident data runs (mapping pairs) into `(lcn, cluster_count)` extents.
pub fn decode_data_runs(runs: &[u8]) -> Vec<DataRun> {
    let mut out = Vec::new();
    let mut i = 0usize;
    let mut prev_lcn: i64 = 0;

    while i < runs.len() {
        let header = runs[i];
        i += 1;
        if header == 0 {
            break;
        }
        let len_size = (header & 0x0F) as usize;
        let off_size = ((header >> 4) & 0x0F) as usize;
        if len_size == 0 || len_size > 8 || off_size > 8 || i + len_size + off_size > runs.len() {
            break;
        }

        // Unsigned little-endian cluster length
        let mut cluster_count: u64 = 0;
        for b in 0..len_size {
            cluster_count |= (runs[i + b] as u64) << (b * 8);
        }
        i += len_size;

        if off_size == 0 {
            // Sparse run (no physical LCN on disk)
            continue;
        }

        // Signed little-endian LCN delta
        let mut delta: i64 = 0;
        for b in 0..off_size {
            delta |= (runs[i + b] as i64) << (b * 8);
        }
        // Sign-extend if MSB of last byte is set
        if off_size < 8 && (runs[i + off_size - 1] & 0x80) != 0 {
            let mask = !((1i64 << (off_size * 8)) - 1);
            delta |= mask;
        }
        i += off_size;

        prev_lcn = prev_lcn.saturating_add(delta);
        if prev_lcn >= 0 && cluster_count > 0 {
            out.push(DataRun {
                lcn: prev_lcn,
                cluster_count,
            });
        }
    }
    out
}

/// Parses a single fixup-applied MFT record slice.
/// Returns `None` if the record is not in use or malformed.
pub fn parse_mft_record(
    record: &[u8],
    fallback_frn: u64,
    extract_data_runs: bool,
) -> Option<ParsedMftRecord> {
    if record.len() < 48 || &record[0..4] != b"FILE" {
        return None;
    }
    let flags = u16::from_le_bytes([record[22], record[23]]);
    if (flags & MFT_FLAG_IN_USE) == 0 {
        return None;
    }

    let first_attr_off = u16::from_le_bytes([record[20], record[21]]) as usize;
    let used_size = u32::from_le_bytes([record[24], record[25], record[26], record[27]]) as usize;
    let limit = used_size.min(record.len());
    if first_attr_off < 42 || first_attr_off >= limit {
        return None;
    }

    let base_ref_raw = u64::from_le_bytes(record[32..40].try_into().ok()?);
    let base_frn = base_ref_raw & 0x0000_FFFF_FFFF_FFFF;
    let frn = if record.len() >= 48 {
        let stored = u32::from_le_bytes([record[44], record[45], record[46], record[47]]) as u64;
        if stored != 0 || fallback_frn == 0 {
            stored
        } else {
            fallback_frn
        }
    } else {
        fallback_frn
    };

    let mut parsed = ParsedMftRecord {
        frn,
        base_frn,
        is_dir: (flags & MFT_FLAG_DIRECTORY) != 0,
        name_namespace: 255,
        ..Default::default()
    };

    let mut fn_logical = 0u64;
    let mut fn_physical = 0u64;

    let mut off = first_attr_off;
    while off + 8 <= limit {
        let attr_type = u32::from_le_bytes([
            record[off],
            record[off + 1],
            record[off + 2],
            record[off + 3],
        ]);
        if attr_type == ATTR_END_MARKER {
            break;
        }
        let attr_len = u32::from_le_bytes([
            record[off + 4],
            record[off + 5],
            record[off + 6],
            record[off + 7],
        ]) as usize;
        if attr_len < 16 || off + attr_len > limit {
            break;
        }
        let attr = &record[off..off + attr_len];
        let non_resident = attr[8];
        let attr_name_len = attr[9];
        let attr_flags = u16::from_le_bytes([attr[12], attr[13]]);

        match attr_type {
            ATTR_ATTRIBUTE_LIST => {
                parsed.has_attribute_list = true;
            }
            ATTR_STANDARD_INFORMATION if non_resident == 0 && attr.len() >= 24 => {
                let val_len = u32::from_le_bytes([attr[16], attr[17], attr[18], attr[19]]) as usize;
                let val_off = u16::from_le_bytes([attr[20], attr[21]]) as usize;
                if val_off + val_len <= attr.len() && val_len >= 36 {
                    let val = &attr[val_off..val_off + val_len];
                    parsed.std_attrs = u32::from_le_bytes([val[32], val[33], val[34], val[35]]);
                }
            }
            ATTR_FILE_NAME if non_resident == 0 && attr.len() >= 24 => {
                let val_len = u32::from_le_bytes([attr[16], attr[17], attr[18], attr[19]]) as usize;
                let val_off = u16::from_le_bytes([attr[20], attr[21]]) as usize;
                if val_off + val_len <= attr.len() && val_len >= 66 {
                    let val = &attr[val_off..val_off + val_len];
                    let name_chars = val[64] as usize;
                    let ns = val[65];
                    let byte_len = name_chars * 2;
                    if 66 + byte_len <= val.len() {
                        // Prefer Win32 (1) or Win32&DOS (3) or POSIX (0) over DOS-only (2)
                        let better = parsed.name.is_empty()
                            || (parsed.name_namespace == 2 && ns != 2)
                            || (ns == 1 && parsed.name_namespace != 1 && parsed.name_namespace != 3);
                        if better {
                            let parent_raw = u64::from_le_bytes(val[0..8].try_into().ok()?);
                            parsed.parent_frn = parent_raw & 0x0000_FFFF_FFFF_FFFF;
                            fn_physical = u64::from_le_bytes(val[40..48].try_into().ok()?);
                            fn_logical = u64::from_le_bytes(val[48..56].try_into().ok()?);
                            parsed.fn_attrs =
                                u32::from_le_bytes([val[56], val[57], val[58], val[59]]);
                            parsed.name_namespace = ns;

                            let mut utf16 = Vec::with_capacity(name_chars);
                            for pair in val[66..66 + byte_len].chunks_exact(2) {
                                utf16.push(u16::from_le_bytes([pair[0], pair[1]]));
                            }
                            parsed.name = String::from_utf16_lossy(&utf16);
                        }
                    }
                }
            }
            ATTR_DATA if attr_name_len == 0 => {
                if non_resident == 0 && attr.len() >= 24 {
                    let val_len =
                        u32::from_le_bytes([attr[16], attr[17], attr[18], attr[19]]) as u64;
                    parsed.logical_bytes = val_len;
                    parsed.physical_bytes = val_len;
                    parsed.has_unnamed_data = true;
                } else if non_resident == 1 && attr.len() >= 64 {
                    let start_vcn = u64::from_le_bytes(attr[16..24].try_into().ok()?);
                    let run_off = u16::from_le_bytes([attr[32], attr[33]]) as usize;
                    let comp_unit = u16::from_le_bytes([attr[34], attr[35]]);
                    if start_vcn == 0 {
                        let alloc_size = u64::from_le_bytes(attr[40..48].try_into().ok()?);
                        let real_size = u64::from_le_bytes(attr[48..56].try_into().ok()?);
                        // For sparse (0x8000) or compressed (0x0001) attributes with compression_unit > 0
                        // (or sparse flag), NTFS stores actual disk-allocated size at offset 64..72.
                        let is_sparse_or_comp =
                            (attr_flags & 0x8001) != 0 || comp_unit > 0;
                        let phys = if is_sparse_or_comp && attr.len() >= 72 && run_off >= 72 {
                            u64::from_le_bytes(attr[64..72].try_into().ok()?)
                        } else {
                            alloc_size
                        };
                        parsed.logical_bytes = real_size;
                        parsed.physical_bytes = phys;
                        parsed.has_unnamed_data = true;
                    }
                    if extract_data_runs && run_off < attr.len() {
                        parsed.data_runs.extend(decode_data_runs(&attr[run_off..]));
                    }
                }
            }
            ATTR_REPARSE_POINT if non_resident == 0 && attr.len() >= 24 => {
                let val_len = u32::from_le_bytes([attr[16], attr[17], attr[18], attr[19]]) as usize;
                let val_off = u16::from_le_bytes([attr[20], attr[21]]) as usize;
                if val_off + val_len <= attr.len() && val_len >= 4 {
                    let val = &attr[val_off..val_off + val_len];
                    parsed.reparse_tag = u32::from_le_bytes([val[0], val[1], val[2], val[3]]);
                }
            }
            _ => {}
        }

        off += attr_len;
    }

    if !parsed.has_unnamed_data && !parsed.is_dir {
        parsed.logical_bytes = fn_logical;
        parsed.physical_bytes = fn_physical;
    }

    Some(parsed)
}

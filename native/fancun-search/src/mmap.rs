use std::io;
use std::path::Path;

#[cfg(windows)]
mod win_mmap {
    use std::ffi::c_void;
    use std::io;
    use std::path::Path;
    use std::slice;

    const GENERIC_READ: u32 = 0x8000_0000;
    const FILE_SHARE_READ: u32 = 0x0000_0001;
    const FILE_SHARE_WRITE: u32 = 0x0000_0002;
    const FILE_SHARE_DELETE: u32 = 0x0000_0004;
    const OPEN_EXISTING: u32 = 3;
    const FILE_ATTRIBUTE_NORMAL: u32 = 0x0000_0080;
    const PAGE_READONLY: u32 = 0x02;
    const FILE_MAP_READ: u32 = 0x0004;
    const INVALID_HANDLE_VALUE: *mut c_void = (-1isize) as *mut c_void;

    #[link(name = "kernel32")]
    extern "system" {
        fn CreateFileW(
            lpFileName: *const u16,
            dwDesiredAccess: u32,
            dwShareMode: u32,
            lpSecurityAttributes: *const c_void,
            dwCreationDisposition: u32,
            dwFlagsAndAttributes: u32,
            hTemplateFile: *mut c_void,
        ) -> *mut c_void;
        fn GetFileSizeEx(hFile: *mut c_void, lpFileSize: *mut i64) -> i32;
        fn CreateFileMappingW(
            hFile: *mut c_void,
            lpFileMappingAttributes: *const c_void,
            flProtect: u32,
            dwMaximumSizeHigh: u32,
            dwMaximumSizeLow: u32,
            lpName: *const u16,
        ) -> *mut c_void;
        fn MapViewOfFile(
            hFileMappingObject: *mut c_void,
            dwDesiredAccess: u32,
            dwFileOffsetHigh: u32,
            dwFileOffsetLow: u32,
            dwNumberOfBytesToMap: usize,
        ) -> *mut c_void;
        fn UnmapViewOfFile(lpBaseAddress: *const c_void) -> i32;
        fn CloseHandle(hObject: *mut c_void) -> i32;
    }

    pub struct MmapView {
        ptr: *const u8,
        len: usize,
        mapping: *mut c_void,
        file: *mut c_void,
    }

    unsafe impl Send for MmapView {}
    unsafe impl Sync for MmapView {}

    impl MmapView {
        pub fn open(path: &Path) -> io::Result<Self> {
            let mut wide: Vec<u16> = path
                .as_os_str()
                .to_string_lossy()
                .encode_utf16()
                .collect();
            wide.push(0);

            let file = unsafe {
                CreateFileW(
                    wide.as_ptr(),
                    GENERIC_READ,
                    FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE,
                    std::ptr::null(),
                    OPEN_EXISTING,
                    FILE_ATTRIBUTE_NORMAL,
                    std::ptr::null_mut(),
                )
            };
            if file == INVALID_HANDLE_VALUE || file.is_null() {
                return Err(io::Error::last_os_error());
            }

            let mut size: i64 = 0;
            if unsafe { GetFileSizeEx(file, &mut size) } == 0 || size <= 0 {
                let err = io::Error::last_os_error();
                unsafe {
                    CloseHandle(file);
                }
                return Err(if size == 0 {
                    io::Error::new(io::ErrorKind::InvalidData, "empty index file")
                } else {
                    err
                });
            }

            let mapping = unsafe {
                CreateFileMappingW(
                    file,
                    std::ptr::null(),
                    PAGE_READONLY,
                    0,
                    0,
                    std::ptr::null(),
                )
            };
            if mapping.is_null() {
                let err = io::Error::last_os_error();
                unsafe {
                    CloseHandle(file);
                }
                return Err(err);
            }

            let view = unsafe { MapViewOfFile(mapping, FILE_MAP_READ, 0, 0, 0) };
            if view.is_null() {
                let err = io::Error::last_os_error();
                unsafe {
                    CloseHandle(mapping);
                    CloseHandle(file);
                }
                return Err(err);
            }

            Ok(Self {
                ptr: view as *const u8,
                len: size as usize,
                mapping,
                file,
            })
        }

        #[inline]
        pub fn as_bytes(&self) -> &[u8] {
            unsafe { slice::from_raw_parts(self.ptr, self.len) }
        }
    }

    impl Drop for MmapView {
        fn drop(&mut self) {
            unsafe {
                if !self.ptr.is_null() {
                    UnmapViewOfFile(self.ptr as *const c_void);
                }
                if !self.mapping.is_null() {
                    CloseHandle(self.mapping);
                }
                if !self.file.is_null() && self.file != INVALID_HANDLE_VALUE {
                    CloseHandle(self.file);
                }
            }
        }
    }
}

#[cfg(not(windows))]
mod unix_fallback {
    use std::fs;
    use std::io;
    use std::path::Path;

    pub struct MmapView {
        data: Vec<u8>,
    }

    impl MmapView {
        pub fn open(path: &Path) -> io::Result<Self> {
            let data = fs::read(path)?;
            if data.is_empty() {
                return Err(io::Error::new(io::ErrorKind::InvalidData, "empty index file"));
            }
            Ok(Self { data })
        }

        #[inline]
        pub fn as_bytes(&self) -> &[u8] {
            &self.data
        }
    }
}

#[cfg(windows)]
pub use win_mmap::MmapView;

#[cfg(not(windows))]
pub use unix_fallback::MmapView;

pub fn open_readonly(path: &Path) -> io::Result<MmapView> {
    MmapView::open(path)
}

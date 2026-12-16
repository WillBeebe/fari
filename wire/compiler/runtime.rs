
// Safe surface for the generated program. The shared Fari runtime owns each
// handset and keeps the signing keys and the session itself behind a handle.
use farirt::{run, Session};

mod farirt {
    use std::ffi::{c_char, c_int, CString};
    use std::marker::PhantomData;
    use std::ptr;

    const FRAME: usize = 256;
    const STREAM: usize = 4096;

    #[cfg_attr(target_os = "macos", link(name = "CoreFoundation", kind = "framework"))]
    #[cfg_attr(target_os = "macos", link(name = "Security", kind = "framework"))]
    extern "C" {
        fn FariRun(
            argc: c_int, argv: *const *const c_char, digest: *const c_char,
            defaults: *const u16, default_count: c_int,
        ) -> c_int;
        fn FariSend(
            handle: usize, line: c_int, name: *const c_char, from: *const c_char,
            kind: *const c_char, payload: *const u16, count: c_int, reply: *const c_char,
            id: *mut c_char, tokens: *mut u16,
        ) -> c_int;
        fn FariServe(
            handle: usize, line: c_int, path: *const c_char, payload: *const u16, count: c_int,
        ) -> c_int;
        fn FariFailed(handle: usize, line: c_int, expect: *const c_char);
    }

    fn data<T>(slice: &[T]) -> *const T {
        if slice.is_empty() { ptr::null() } else { slice.as_ptr() }
    }

    pub(super) fn run(digest: &str, defaults: &[u16]) {
        let args: Vec<_> = std::env::args_os().skip(1)
            .map(|arg| CString::new(arg.as_encoded_bytes()).expect("NUL in argument"))
            .collect();
        let argv: Vec<_> = args.iter().map(|arg| arg.as_ptr()).collect();
        let digest = CString::new(digest).expect("invalid source digest");
        let argc = c_int::try_from(argv.len()).expect("too many arguments");
        let count = c_int::try_from(defaults.len()).expect("too many defaults");
        // SAFETY: FariRun only reads these buffers and returns synchronously.
        // The CString owners, argument vector and defaults live through the call.
        let status = unsafe {
            FariRun(argc, data(&argv), digest.as_ptr(), data(defaults), count)
        };
        if status != 0 {
            std::process::exit(1);
        }
    }

    // Neither Send nor Sync. A program can only borrow this for the callback.
    pub(super) struct Session(usize, PhantomData<*mut ()>);

    #[allow(dead_code)]
    pub(super) struct Receipt {
        pub(super) id: String,
        pub(super) tokens: Vec<u16>,
    }

    impl Session {
        pub(super) fn send(
            &self, line: c_int, name: &str, from: &str, kind: &str,
            payload: &[u16], reply: &str,
        ) -> Result<Receipt, ()> {
            if payload.len() > FRAME {
                return Err(());
            }
            let name = CString::new(name).map_err(|_| ())?;
            let from = CString::new(from).map_err(|_| ())?;
            let kind = CString::new(kind).map_err(|_| ())?;
            let reply = CString::new(reply).map_err(|_| ())?;
            let mut id = [0u8; 65];
            let mut tokens = [0u16; STREAM];
            // SAFETY: the callback owns a live handle. The bridge reads the
            // arguments during this call and writes at most 65 bytes for the
            // hex ID with terminator and 4096 symbols for an assembled stream.
            let count = unsafe {
                FariSend(
                    self.0, line, name.as_ptr(), from.as_ptr(), kind.as_ptr(),
                    data(payload), payload.len() as c_int, reply.as_ptr(),
                    id.as_mut_ptr().cast(), tokens.as_mut_ptr(),
                )
            };
            let count = usize::try_from(count).map_err(|_| ())?;
            if count > STREAM || id[64] != 0 || !id[..64].iter().all(u8::is_ascii_hexdigit) {
                return Err(());
            }
            let tokens = tokens[..count].to_vec();
            let id = String::from_utf8(id[..64].to_vec()).map_err(|_| ())?;
            Ok(Receipt { id, tokens })
        }

        #[allow(dead_code)]
        pub(super) fn serve(&self, line: c_int, path: &str, payload: &[u16]) -> Result<(), ()> {
            if payload.len() > STREAM || payload.iter().any(|&v| v > 15) {
                return Err(());
            }
            let path = CString::new(path).map_err(|_| ())?;
            // SAFETY: the live session owns the handle. FariServe borrows
            // these buffers only during the call and copies any retained data.
            let status = unsafe {
                FariServe(self.0, line, path.as_ptr(), data(payload), payload.len() as c_int)
            };
            if status == 0 { Ok(()) } else { Err(()) }
        }

        #[allow(dead_code)]
        pub(super) fn fail(&self, line: c_int, expect: &str) -> Result<(), ()> {
            let expect = CString::new(expect).map_err(|_| ())?;
            // SAFETY: the handle and the NUL-terminated message remain live
            // through this synchronous call. The bridge records the error.
            unsafe { FariFailed(self.0, line, expect.as_ptr()) };
            Err(())
        }
    }

    // SAFETY: called once by FariRun with a live handle and an immutable,
    // aligned array of count symbols valid until the callback returns.
    #[no_mangle]
    pub unsafe extern "C" fn fari_program(handle: usize, input: *const u16, count: c_int) -> c_int {
        let outcome = std::panic::catch_unwind(|| {
            let input = match count {
                0 => &[][..],
                n if n > 0 && n as usize <= FRAME && !input.is_null() => {
                    // SAFETY: the runtime guarantees the buffer above.
                    unsafe { std::slice::from_raw_parts(input, n as usize) }
                }
                _ => return Err(()),
            };
            super::program(&Session(handle, PhantomData), input)
        });
        match outcome {
            Ok(Ok(())) => 0,
            _ => 1,
        }
    }
}

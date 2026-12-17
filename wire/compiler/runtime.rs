
// Safe surface for the generated program. The shared Fari runtime owns each
// handset and keeps the signing keys and the session itself behind a handle.
#[allow(unused_imports)]
use farirt::{run, run_v2, Session};

mod farirt {
    use std::cell::Cell;
    use std::ffi::{c_char, c_int, CString};
    use std::marker::PhantomData;
    use std::ptr;

    #[derive(Clone, Copy)]
    struct Limits {
        version: c_int,
        input: usize,
        frame: usize,
        stream: usize,
        loop_cap: usize,
    }

    impl Limits {
        const fn v0() -> Self {
            Self {
                version: 0,
                input: 256,
                frame: 256,
                stream: 4096,
                loop_cap: 256,
            }
        }

        const fn v1() -> Self {
            Self {
                version: 1,
                input: 4096,
                frame: 4096,
                stream: 65536,
                loop_cap: 4096,
            }
        }

        const fn for_version(version: c_int) -> Self {
            match version {
                1 => Self::v1(),
                _ => Self::v0(),
            }
        }
    }

    thread_local! {
        static ACTIVE_VERSION: Cell<c_int> = const { Cell::new(0) };
    }

    struct VersionGuard(c_int);

    impl VersionGuard {
        fn enter(version: c_int) -> Self {
            let prev = ACTIVE_VERSION.with(|v| {
                let old = v.get();
                v.set(version);
                old
            });
            Self(prev)
        }
    }

    impl Drop for VersionGuard {
        fn drop(&mut self) {
            ACTIVE_VERSION.with(|v| v.set(self.0));
        }
    }

    #[cfg_attr(target_os = "macos", link(name = "CoreFoundation", kind = "framework"))]
    #[cfg_attr(target_os = "macos", link(name = "Security", kind = "framework"))]
    #[allow(dead_code)]
    extern "C" {
        fn FariRun(
            argc: c_int, argv: *const *const c_char, digest: *const c_char,
            defaults: *const u16, default_count: c_int,
        ) -> c_int;
        fn FariRunV2(
            argc: c_int, argv: *const *const c_char, digest: *const c_char,
            defaults: *const u16, default_count: c_int, version: c_int,
        ) -> c_int;
        fn FariSend(
            handle: usize, line: c_int, name: *const c_char, from: *const c_char,
            kind: *const c_char, payload: *const u16, count: c_int, reply: *const c_char,
            id: *mut c_char, tokens: *mut u16,
        ) -> c_int;
        fn FariSendV2(
            handle: usize, line: c_int, name: *const c_char, from: *const c_char,
            kind: *const c_char, payload: *const u16, count: c_int, reply: *const c_char,
            id: *mut c_char, tokens: *mut u16, out_cap: c_int,
        ) -> c_int;
        fn FariServe(
            handle: usize, line: c_int, path: *const c_char, payload: *const u16, count: c_int,
        ) -> c_int;
        fn FariRemember(
            handle: usize, line: c_int, observation: *const u16, observation_count: c_int,
            decision: *const u16, decision_count: c_int, confidence: f64,
        ) -> c_int;
        fn FariRecalls(
            handle: usize, line: c_int, observation: *const u16, observation_count: c_int,
            decision: *const u16, decision_count: c_int, threshold: f64,
        ) -> c_int;
        fn FariGorilla(handle: usize, name: *const c_char, retain: c_int, page: c_int) -> c_int;
        fn FariRecent(handle: usize, count: c_int, step: c_int, dst: *mut u16) -> c_int;
        fn FariFailed(handle: usize, line: c_int, expect: *const c_char);
    }

    fn data<T>(slice: &[T]) -> *const T {
        if slice.is_empty() { ptr::null() } else { slice.as_ptr() }
    }

    #[allow(dead_code)]
    pub(super) fn run(digest: &str, defaults: &[u16]) {
        let args: Vec<_> = std::env::args_os().skip(1)
            .map(|arg| CString::new(arg.as_encoded_bytes()).expect("NUL in argument"))
            .collect();
        let argv: Vec<_> = args.iter().map(|arg| arg.as_ptr()).collect();
        let digest = CString::new(digest).expect("invalid source digest");
        let argc = c_int::try_from(argv.len()).expect("too many arguments");
        let count = c_int::try_from(defaults.len()).expect("too many defaults");
        let _guard = VersionGuard::enter(0);
        // SAFETY: FariRun only reads these buffers and returns synchronously.
        // The CString owners, argument vector and defaults live through the call.
        let status = unsafe {
            FariRun(argc, data(&argv), digest.as_ptr(), data(defaults), count)
        };
        if status != 0 {
            std::process::exit(1);
        }
    }

    #[allow(dead_code)]
    pub(super) fn run_v2(digest: &str, defaults: &[u16], version: c_int) {
        assert!(version == 0 || version == 1, "unsupported ABI version");
        let args: Vec<_> = std::env::args_os().skip(1)
            .map(|arg| CString::new(arg.as_encoded_bytes()).expect("NUL in argument"))
            .collect();
        let argv: Vec<_> = args.iter().map(|arg| arg.as_ptr()).collect();
        let digest = CString::new(digest).expect("invalid source digest");
        let argc = c_int::try_from(argv.len()).expect("too many arguments");
        let count = c_int::try_from(defaults.len()).expect("too many defaults");
        let _guard = VersionGuard::enter(version);
        // SAFETY: FariRunV2 only reads these buffers and returns synchronously.
        // The CString owners, argument vector and defaults live through the call.
        let status = unsafe {
            FariRunV2(argc, data(&argv), digest.as_ptr(), data(defaults), count, version)
        };
        if status != 0 {
            std::process::exit(1);
        }
    }

    // Neither Send nor Sync. A program can only borrow this for the callback.
    pub(super) struct Session(usize, Limits, PhantomData<*mut ()>);

    #[allow(dead_code)]
    pub(super) struct Receipt {
        pub(super) id: String,
        pub(super) tokens: Vec<u16>,
    }

    // Each timeline code fits in 15 nibbles plus one length nibble.
    fn valid_code(symbols: &[u16]) -> bool {
        (1..=15).contains(&symbols.len()) && symbols.iter().all(|&v| v <= 15)
    }

    impl Session {
        #[allow(dead_code)]
        pub(super) fn gorilla(&self, name: &str, retain: c_int, page: c_int) -> Result<(), ()> {
            let name = CString::new(name).map_err(|_| ())?;
            // SAFETY: the name is borrowed only for the duration of this callback.
            let status = unsafe { FariGorilla(self.0, name.as_ptr(), retain, page) };
            if status == 0 { Ok(()) } else { Err(()) }
        }

        #[allow(dead_code)]
        pub(super) fn recent(&self, count: usize, step: usize) -> Result<Option<(Receipt, Receipt)>, ()> {
            if !(1..=self.1.loop_cap).contains(&count) || step >= count { return Err(()); }
            let mut words = [0u16; 32];
            // SAFETY: the bridge fills one pair of 16 u16 values. The owned
            // buffer stays live for the synchronous call and no pointer escapes.
            match unsafe { FariRecent(self.0, count as c_int, step as c_int, words.as_mut_ptr()) } {
                0 => return Ok(None),
                1 => (),
                _ => return Err(()),
            }
            let word = |data: &[u16]| {
                let n = data[0] as usize;
                if !(1..=15).contains(&n) || !valid_code(&data[1..=n]) { return Err(()); }
                Ok(Receipt { id: String::new(), tokens: data[1..=n].to_vec() })
            };
            Ok(Some((word(&words[..16])?, word(&words[16..])?)))
        }

        pub(super) fn send(
            &self, line: c_int, name: &str, from: &str, kind: &str,
            payload: &[u16], reply: &str,
        ) -> Result<Receipt, ()> {
            if payload.len() > self.1.frame {
                return Err(());
            }
            let name = CString::new(name).map_err(|_| ())?;
            let from = CString::new(from).map_err(|_| ())?;
            let kind = CString::new(kind).map_err(|_| ())?;
            let reply = CString::new(reply).map_err(|_| ())?;
            let mut id = [0u8; 65];
            let mut tokens = vec![0u16; self.1.stream];
            // SAFETY: the callback owns a live handle. The bridge reads the
            // arguments during this call and writes at most 65 bytes for the
            // hex ID with terminator and `tokens.len()` symbols on the heap.
            let count = unsafe {
                if self.1.version == 0 {
                    FariSend(
                        self.0, line, name.as_ptr(), from.as_ptr(), kind.as_ptr(),
                        data(payload), payload.len() as c_int, reply.as_ptr(),
                        id.as_mut_ptr().cast(), tokens.as_mut_ptr(),
                    )
                } else {
                    FariSendV2(
                        self.0, line, name.as_ptr(), from.as_ptr(), kind.as_ptr(),
                        data(payload), payload.len() as c_int, reply.as_ptr(),
                        id.as_mut_ptr().cast(), tokens.as_mut_ptr(), tokens.len() as c_int,
                    )
                }
            };
            let count = usize::try_from(count).map_err(|_| ())?;
            if count > tokens.len() || id[64] != 0 || !id[..64].iter().all(u8::is_ascii_hexdigit) {
                return Err(());
            }
            tokens.truncate(count);
            let id = String::from_utf8(id[..64].to_vec()).map_err(|_| ())?;
            Ok(Receipt { id, tokens })
        }

        #[allow(dead_code)]
        pub(super) fn serve(&self, line: c_int, path: &str, payload: &[u16]) -> Result<(), ()> {
            if payload.len() > self.1.stream || payload.iter().any(|&v| v > 15) {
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
        pub(super) fn remember(
            &self, line: c_int, observation: &[u16], decision: &[u16], confidence: f64,
        ) -> Result<(), ()> {
            if !valid_code(observation) || !valid_code(decision) || !(0.0..=1.0).contains(&confidence) {
                return Err(());
            }
            // SAFETY: both slices remain live for the synchronous call. The bridge
            // copies the values it retains, and no foreign pointer escapes.
            let status = unsafe {
                FariRemember(
                    self.0, line, data(observation), observation.len() as c_int,
                    data(decision), decision.len() as c_int, confidence,
                )
            };
            if status == 0 { Ok(()) } else { Err(()) }
        }

        #[allow(dead_code)]
        pub(super) fn recalls(
            &self, line: c_int, observation: &[u16], decision: &[u16], threshold: f64,
        ) -> Result<bool, ()> {
            if !valid_code(observation) || !valid_code(decision) || !(0.0..=1.0).contains(&threshold) {
                return Err(());
            }
            // SAFETY: FariRecalls reads both borrowed slices only during this call.
            let status = unsafe {
                FariRecalls(
                    self.0, line, data(observation), observation.len() as c_int,
                    data(decision), decision.len() as c_int, threshold,
                )
            };
            match status {
                0 => Ok(false),
                1 => Ok(true),
                _ => Err(()),
            }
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

    // SAFETY: called once by FariRun / FariRunV2 with a live handle and an
    // immutable, aligned array of count symbols valid until the callback returns.
    #[no_mangle]
    pub unsafe extern "C" fn fari_program(handle: usize, input: *const u16, count: c_int) -> c_int {
        let lim = Limits::for_version(ACTIVE_VERSION.with(|v| v.get()));
        let outcome = std::panic::catch_unwind(|| {
            let input = match count {
                0 => &[][..],
                n if n > 0 && n as usize <= lim.input && !input.is_null() => {
                    // SAFETY: the runtime guarantees the buffer above.
                    unsafe { std::slice::from_raw_parts(input, n as usize) }
                }
                _ => return Err(()),
            };
            super::program(&Session(handle, lim, PhantomData), input)
        });
        match outcome {
            Ok(Ok(())) => 0,
            _ => 1,
        }
    }
}

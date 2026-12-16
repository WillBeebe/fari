//! Fari Timeline Codec v1 and v2. Native Rust implementation, independent of the Go codec.
//! rustc --edition=2021 -O codec.rs -o faritime-rs
//! rustc --edition=2021 --test codec.rs -o test-codec && ./test-codec
#![forbid(unsafe_code)]

mod seek;

use std::env;
use std::fs;
use std::hint::black_box;
use std::io::{self, Read, Write};
use std::time::Instant;

const MAX_EVENTS: usize = 4096;
const MAX_TIME: u64 = i64::MAX as u64;
const RAW_SIZE: usize = 32;
// Count + first event + at most 74 bits of time and 3 * 78 bits per later event.
const MAX_BYTES: usize = 34 + (MAX_EVENTS - 1) * 39;
type Result<T> = std::result::Result<T, &'static str>;

#[derive(Clone, Copy, Debug, Eq, PartialEq)]
struct Event {
    time: u64,
    observation: u64,
    decision: u64,
    // Keep the original IEEE-754 representation, including negative zero.
    confidence: u64,
}

impl Event {
    #[inline]
    fn validate(self) -> Result<()> {
        if self.time > MAX_TIME {
            return Err("timestamp outside v1 range");
        }
        if !(0.0..=1.0).contains(&f64::from_bits(self.confidence)) {
            return Err("confidence must be finite and in [0,1]");
        }
        Ok(())
    }
}

fn parse_raw(raw: &[u8]) -> Result<Vec<Event>> {
    if raw.is_empty() || raw.len() % RAW_SIZE != 0 {
        return Err("expected complete 32-byte events");
    }
    let mut rows = Vec::with_capacity(raw.len() / RAW_SIZE);
    for row in raw.chunks_exact(RAW_SIZE) {
        let word = |i: usize| u64::from_le_bytes(row[i..i + 8].try_into().unwrap());
        rows.push(Event {
            time: word(0),
            observation: word(8),
            decision: word(16),
            confidence: word(24),
        });
    }
    Ok(rows)
}

fn serialize(rows: &[Event]) -> Vec<u8> {
    let mut out = Vec::with_capacity(rows.len() * RAW_SIZE);
    for e in rows {
        for word in [e.time, e.observation, e.decision, e.confidence] {
            out.extend_from_slice(&word.to_le_bytes());
        }
    }
    out
}

// The next bit always occupies the most significant unused position.
// Whole words flush with one store. No per-bit loop or unchecked access.
struct Writer {
    data: Vec<u8>,
    head: u64,
    used: u32,
}

impl Writer {
    fn new(count: usize) -> Self {
        let mut data = Vec::with_capacity(34 + (count - 1) * 8);
        data.extend_from_slice(&(count as u16).to_be_bytes());
        Self {
            data,
            head: 0,
            used: 0,
        }
    }

    #[inline(always)]
    fn put(&mut self, value: u64, width: u32) {
        debug_assert!((1..=64).contains(&width) && (width == 64 || value >> width == 0));
        let free = 64 - self.used;
        if width < free {
            self.head |= value << (free - width);
            self.used += width;
        } else {
            self.used = width - free;
            let word = self.head | (value >> self.used);
            self.data.extend_from_slice(&word.to_be_bytes());
            self.head = if self.used == 0 {
                0
            } else {
                value << (64 - self.used)
            };
        }
    }

    fn finish(mut self) -> Vec<u8> {
        self.data
            .extend_from_slice(&self.head.to_be_bytes()[..((self.used + 7) / 8) as usize]);
        self.data
    }
}

struct Reader<'a> {
    rest: &'a [u8],
    head: u64,
    left: u32,
}

impl<'a> Reader<'a> {
    #[inline(always)]
    fn take(&mut self, mut width: u32) -> Result<u64> {
        debug_assert!((1..=64).contains(&width));
        let mut high = 0;
        if self.left < width {
            if self.left != 0 {
                high = self.head >> (64 - width);
                width -= self.left;
            }
            if self.rest.len() >= 8 {
                self.head = u64::from_be_bytes(self.rest[..8].try_into().unwrap());
                self.rest = &self.rest[8..];
                self.left = 64;
            } else {
                self.left = (self.rest.len() * 8) as u32;
                if width > self.left {
                    return Err("truncated bitstream");
                }
                let mut word = [0; 8];
                word[..self.rest.len()].copy_from_slice(self.rest);
                self.head = u64::from_be_bytes(word);
                self.rest = &[];
            }
        }
        let value = high | (self.head >> (64 - width));
        // A 64-bit read leaves no valid bits. The next read refills before use.
        self.head = self.head.wrapping_shl(width);
        self.left -= width;
        Ok(value)
    }

    fn finish(self) -> Result<()> {
        if !self.rest.is_empty() || self.left > 7 || (self.left != 0 && self.head != 0) {
            return Err("unexpected trailing bytes or nonzero padding");
        }
        Ok(())
    }
}

#[inline]
fn put_delta<const V2: bool>(w: &mut Writer, dd: i64) {
    match dd {
        0 => w.put(0, 1),
        -64..=63 => w.put(0b10 << 7 | dd as u64 & 0x7f, 9),
        -256..=255 => w.put(0b110 << 9 | dd as u64 & 0x1ff, 12),
        -2048..=2047 => w.put(0b1110 << 12 | dd as u64 & 0xfff, 16),
        _ if V2 => {
            let zigzag = ((dd as u64) << 1) ^ ((dd >> 63) as u64);
            let width = 64 - zigzag.leading_zeros();
            w.put((0b1111 << 6 | (width - 1)) as u64, 10);
            w.put(zigzag, width);
        }
        _ => {
            w.put(0b1111, 4);
            w.put(dd as u64, 64)
        }
    }
}

#[inline]
fn take_delta<const V2: bool>(r: &mut Reader) -> Result<i64> {
    if r.take(1)? == 0 {
        return Ok(0);
    }
    let (width, lower, upper) = if r.take(1)? == 0 {
        (7, 0, 0)
    } else if r.take(1)? == 0 {
        (9, -64, 63)
    } else if r.take(1)? == 0 {
        (12, -256, 255)
    } else if V2 {
        let width = r.take(6)? as u32 + 1;
        let zigzag = r.take(width)?;
        let dd = ((zigzag >> 1) as i64) ^ -((zigzag & 1) as i64);
        if zigzag >> (width - 1) == 0 || (-2048..=2047).contains(&dd) {
            return Err("noncanonical zigzag delta");
        }
        return Ok(dd);
    } else {
        (64, -2048, 2047)
    };
    let shift = 64 - width;
    let dd = ((r.take(width)? << shift) as i64) >> shift;
    if (lower..=upper).contains(&dd) {
        return Err("noncanonical time delta");
    }
    Ok(dd)
}

#[derive(Clone, Copy, Default)]
struct Window {
    width: u32,
    trailing: u32,
}

impl Window {
    #[inline(always)]
    fn covers(self, width: u32, trailing: u32) -> bool {
        self.trailing <= trailing
            && self.trailing + self.width >= trailing + width
            && self.width <= 12 + width
    }

    #[inline]
    fn put(&mut self, w: &mut Writer, xor: u64) {
        if xor == 0 {
            w.put(0, 1);
            return;
        }
        let leading = xor.leading_zeros();
        let trailing = xor.trailing_zeros();
        let width = 64 - leading - trailing;
        if self.covers(width, trailing) {
            w.put(0b10, 2);
        } else {
            w.put((0b11 << 12 | leading << 6 | (width - 1)) as u64, 14);
            *self = Self { width, trailing };
        }
        w.put(xor >> self.trailing, self.width);
    }

    #[inline]
    fn take(&mut self, r: &mut Reader) -> Result<u64> {
        if r.take(1)? == 0 {
            return Ok(0);
        }
        if r.take(1)? == 0 {
            if self.width == 0 {
                return Err("reuse without a window");
            }
            let bits = r.take(self.width)?;
            if bits == 0 || self.width > 12 + 64 - bits.leading_zeros() - bits.trailing_zeros() {
                return Err("noncanonical XOR reuse");
            }
            return Ok(bits << self.trailing);
        }
        let fields = r.take(12)? as u32;
        let leading = fields >> 6;
        let width = (fields & 63) + 1;
        if leading + width > 64 {
            return Err("impossible XOR window");
        }
        let trailing = 64 - leading - width;
        let bits = r.take(width)?;
        if bits & 1 == 0 || bits >> (width - 1) == 0 || self.covers(width, trailing) {
            return Err("noncanonical XOR window");
        }
        *self = Self { width, trailing };
        Ok(bits << trailing)
    }
}

fn encode<const V2: bool>(rows: &[Event]) -> Result<Vec<u8>> {
    if !(1..=MAX_EVENTS).contains(&rows.len()) {
        return Err("block needs 1 to 4096 events");
    }
    let mut prev = rows[0];
    prev.validate()?;
    let mut w = Writer::new(rows.len());
    for word in [prev.time, prev.observation, prev.decision, prev.confidence] {
        w.put(word, 64);
    }
    let mut delta = 0;
    let mut windows = [Window::default(); 3];
    for (idx, &event) in rows[1..].iter().enumerate() {
        event.validate()?;
        let next = event
            .time
            .checked_sub(prev.time)
            .ok_or("decreasing timestamp")?;
        if idx == 0 {
            w.put(next, 63)
        } else {
            put_delta::<V2>(&mut w, next as i64 - delta as i64)
        }
        windows[0].put(&mut w, event.observation ^ prev.observation);
        windows[1].put(&mut w, event.decision ^ prev.decision);
        windows[2].put(&mut w, event.confidence ^ prev.confidence);
        prev = event;
        delta = next;
    }
    Ok(w.finish())
}

fn decode<const V2: bool>(block: &[u8]) -> Result<Vec<Event>> {
    if !(34..=MAX_BYTES).contains(&block.len()) {
        return Err("invalid block size");
    }
    let count = u16::from_be_bytes([block[0], block[1]]) as usize;
    if !(1..=MAX_EVENTS).contains(&count) {
        return Err("invalid event count");
    }
    let mut r = Reader {
        rest: &block[2..],
        head: 0,
        left: 0,
    };
    let mut prev = Event {
        time: r.take(64)?,
        observation: r.take(64)?,
        decision: r.take(64)?,
        confidence: r.take(64)?,
    };
    prev.validate()?;
    let mut rows = Vec::with_capacity(count);
    rows.push(prev);
    let mut delta = 0;
    let mut windows = [Window::default(); 3];
    for idx in 1..count {
        delta = if idx == 1 {
            r.take(63)?
        } else {
            delta
                .checked_add_signed(take_delta::<V2>(&mut r)?)
                .ok_or("delta overflow")?
        };
        let event = Event {
            time: prev.time.checked_add(delta).ok_or("time overflow")?,
            observation: prev.observation ^ windows[0].take(&mut r)?,
            decision: prev.decision ^ windows[1].take(&mut r)?,
            confidence: prev.confidence ^ windows[2].take(&mut r)?,
        };
        event.validate()?;
        rows.push(event);
        prev = event;
    }
    r.finish()?;
    Ok(rows)
}

fn benchmark<const V2: bool>(events: &[Event], size: usize, repeats: usize) -> Result<()> {
    if !(1..=MAX_EVENTS).contains(&size) || repeats == 0 {
        return Err("expected block size 1..4096 and positive repeats");
    }
    let mut blocks = Vec::new();
    let mut bytes = 0;
    for rows in events.chunks(size) {
        let encoded = encode::<V2>(rows)?;
        if decode::<V2>(&encoded)? != rows {
            return Err("bitwise verification failed");
        }
        bytes += encoded.len();
        blocks.push(encoded);
    }
    let mut encode_ns = Vec::new();
    let mut decode_ns = Vec::new();
    for iteration in 0..=repeats {
        let start = Instant::now();
        for rows in events.chunks(size) {
            black_box(encode::<V2>(rows)?);
        }
        let mid = Instant::now();
        for block in &blocks {
            black_box(decode::<V2>(block)?);
        }
        let end = Instant::now();
        if iteration != 0 {
            encode_ns.push((mid - start).as_nanos());
            decode_ns.push((end - mid).as_nanos());
        }
    }
    println!(
        "{{\"events\":{},\"bytes\":{},\"encode_ns\":{:?},\"decode_ns\":{:?}}}",
        events.len(),
        bytes,
        encode_ns,
        decode_ns
    );
    Ok(())
}

fn run() -> Result<()> {
    let mut args = env::args_os().skip(1);
    let cmd = args.next().unwrap_or_default();
    let command = cmd.to_str().ok_or("invalid command")?;
    let args: Vec<_> = args.collect();
    if matches!(command, "pack" | "seekbench") {
        seek::run(command, &args)
    } else if let Some(base) = command.strip_suffix('2') {
        run_mode::<true>(base, &args)
    } else {
        run_mode::<false>(command, &args)
    }
}

// The wire version is explicit. Specialize outside the per-event loops.
fn run_mode<const V2: bool>(cmd: &str, args: &[std::ffi::OsString]) -> Result<()> {
    match (cmd, args) {
        ("encode" | "decode", []) => {
            let mut data = Vec::new();
            io::stdin()
                .take(MAX_BYTES as u64 + 1)
                .read_to_end(&mut data)
                .map_err(|_| "stdin read failed")?;
            let out = if cmd == "encode" {
                encode::<V2>(&parse_raw(&data)?)?
            } else {
                serialize(&decode::<V2>(&data)?)
            };
            io::stdout()
                .write_all(&out)
                .map_err(|_| "stdout write failed")
        }
        ("bench", [path, size, repeats]) => {
            let size = size
                .to_str()
                .and_then(|x| x.parse().ok())
                .ok_or("invalid block size")?;
            let repeats = repeats
                .to_str()
                .and_then(|x| x.parse().ok())
                .ok_or("invalid repeats")?;
            let events = parse_raw(&fs::read(path).map_err(|_| "input read failed")?)?;
            benchmark::<V2>(&events, size, repeats)
        }
        _ => Err("usage: faritime-rs encode[2] | decode[2] | bench[2] FILE BLOCK_SIZE REPEATS | pack FILE PAGE | seekbench FILE PAGE REPEATS"),
    }
}

fn main() {
    if let Err(message) = run() {
        eprintln!("faritime-rs: {message}");
        std::process::exit(1);
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    const ZERO: Event = Event {
        time: 0,
        observation: 0,
        decision: 0,
        confidence: 0,
    };

    #[test]
    fn known_bytes_and_signed_zero() {
        let rows = [
            ZERO,
            Event {
                time: 1,
                observation: 1,
                confidence: (-0.0f64).to_bits(),
                ..ZERO
            },
            Event {
                time: 3,
                decision: 1,
                confidence: (-0.0f64).to_bits(),
                ..ZERO
            },
        ];
        // Independent bit-string fixture, including a 63-bit delta, a column
        // reusing its old window, a fresh window and a sign-only float XOR.
        let mut bytes = vec![0; 34];
        bytes[1] = 3;
        bytes.extend_from_slice(&[0, 0, 0, 0, 0, 0, 0, 3, 254, 5, 128, 6, 3, 127, 192, 128]);
        assert_eq!(encode::<false>(&rows).unwrap(), bytes);
        assert_eq!(decode::<false>(&bytes).unwrap(), rows);
        assert_eq!(parse_raw(&serialize(&rows)).unwrap(), rows);
        for n in 0..bytes.len() {
            assert!(decode::<false>(&bytes[..n]).is_err());
        }
        *bytes.last_mut().unwrap() |= 1;
        assert!(decode::<false>(&bytes).is_err());
        *bytes.last_mut().unwrap() ^= 1;
        bytes.push(0);
        assert!(decode::<false>(&bytes).is_err());
    }

    #[test]
    fn signed_time_boundaries() {
        for dd in [
            -2049i64, -2048, -257, -256, -65, -64, -1, 0, 1, 63, 64, 255, 256, 2047, 2048,
        ] {
            let events = [
                ZERO,
                Event { time: 4096, ..ZERO },
                Event {
                    time: (8192 + dd) as u64,
                    ..ZERO
                },
            ];
            assert_eq!(
                decode::<false>(&encode::<false>(&events).unwrap()).unwrap(),
                events
            );
            let compact = encode::<true>(&events).unwrap();
            assert_eq!(decode::<true>(&compact).unwrap(), events);
            if (-2048..=2047).contains(&dd) {
                assert_eq!(encode::<false>(&events).unwrap(), compact)
            }
        }
        let max = Event {
            time: MAX_TIME,
            ..ZERO
        };
        for rows in [[ZERO, max, max], [ZERO, ZERO, max]] {
            assert_eq!(
                decode::<false>(&encode::<false>(&rows).unwrap()).unwrap(),
                rows
            );
            assert_eq!(
                decode::<true>(&encode::<true>(&rows).unwrap()).unwrap(),
                rows
            );
        }
        let mut overflow = encode::<false>(&[ZERO, Event { time: 1, ..ZERO }]).unwrap();
        overflow[2..10].copy_from_slice(&MAX_TIME.to_be_bytes());
        assert!(decode::<false>(&overflow).is_err());
        assert!(encode::<false>(&[max, ZERO]).is_err());
        assert!(encode::<false>(&[Event {
            time: MAX_TIME + 1,
            ..ZERO
        }])
        .is_err());
    }

    #[test]
    fn zigzag_escapes() {
        for dd in [-2049i64, 2048, 2049, -305419896, i64::MAX, -i64::MAX] {
            let mut w = Writer::new(1);
            put_delta::<true>(&mut w, dd);
            let data = w.finish();
            let mut bits = Reader {
                rest: &data[2..],
                head: 0,
                left: 0,
            };
            assert_eq!(take_delta::<true>(&mut bits).unwrap(), dd);
            bits.finish().unwrap();
        }
        for (width, bits) in [(1, 0), (1, 1), (12, 4095), (14, 4096)] {
            let mut w = Writer::new(1);
            w.put(15, 4);
            w.put((width - 1) as u64, 6);
            w.put(bits, width);
            let data = w.finish();
            let mut reader = Reader {
                rest: &data[2..],
                head: 0,
                left: 0,
            };
            assert!(take_delta::<true>(&mut reader).is_err());
        }
    }

    #[test]
    fn malformed_blocks() {
        assert!(encode::<false>(&[]).is_err());
        assert!(encode::<false>(&vec![ZERO; MAX_EVENTS + 1]).is_err());
        assert!(parse_raw(&[0; 33]).is_err());
        assert!(decode::<false>(&[0; 34]).is_err());
        for bad in [f64::NAN, f64::INFINITY, -0.1, 1.01] {
            assert!(encode::<false>(&[
                ZERO,
                Event {
                    confidence: bad.to_bits(),
                    ..ZERO
                }
            ])
            .is_err());
            let mut data = encode::<false>(&[ZERO]).unwrap();
            data[26..34].copy_from_slice(&bad.to_bits().to_be_bytes());
            assert!(decode::<false>(&data).is_err());
        }
        for (code, n) in [
            (0b10, 2),
            (0b11_111111_000001, 14),
            (0b11_111111_000000_0, 15),
        ] {
            let mut w = Writer::new(2);
            for _ in 0..4 {
                w.put(0, 64)
            }
            w.put(0, 63);
            w.put(code, n);
            w.put(0, 2);
            assert!(decode::<false>(&w.finish()).is_err());
        }
        for (code, n) in [(0b10_0000000, 9), (0b10_1111111, 9)] {
            let mut w = Writer::new(3);
            for _ in 0..4 {
                w.put(0, 64)
            }
            w.put(0, 63);
            w.put(0, 3);
            w.put(code, n); // nonminimal zero or a negative next delta
            w.put(0, 3);
            assert!(decode::<false>(&w.finish()).is_err());
        }
    }

    #[test]
    fn full_block_varied_windows() {
        let mut state = 811u64;
        let mut next = || {
            state ^= state << 13;
            state ^= state >> 7;
            state ^= state << 17;
            state
        };
        let mut time = 0;
        let mut rows = Vec::new();
        for i in 0..MAX_EVENTS {
            time += next() % 10000;
            rows.push(Event {
                time,
                observation: next(),
                decision: next() >> (i % 64),
                confidence: (next() as f64 / u64::MAX as f64).to_bits(),
            });
        }
        assert_eq!(
            decode::<false>(&encode::<false>(&rows).unwrap()).unwrap(),
            rows
        );
        let rows = vec![ZERO; MAX_EVENTS];
        assert_eq!(
            decode::<false>(&encode::<false>(&rows).unwrap()).unwrap(),
            rows
        );
    }

    #[test]
    fn every_admitted_mutation_is_canonical() {
        let data = encode::<false>(&[
            ZERO,
            Event {
                time: 5,
                observation: u64::MAX,
                decision: 0x1fff,
                confidence: 1,
            },
            Event {
                time: 10,
                observation: 1,
                decision: 0x1ff7,
                confidence: 0,
            },
        ])
        .unwrap();
        for bit in 0..data.len() * 8 {
            let mut sample = data.clone();
            sample[bit / 8] ^= 1 << (bit % 8);
            if let Ok(rows) = decode::<false>(&sample) {
                assert_eq!(encode::<false>(&rows).unwrap(), sample);
            }
        }
    }
}

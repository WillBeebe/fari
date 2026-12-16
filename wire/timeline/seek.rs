//! FGI1: sorted observation fingerprints over independent Gorilla v2 pages.
//! A fingerprint only selects candidates. Verify full observations on every hit.
//! The caller must authenticate the whole file before trusting negative answers.

use super::{decode, encode, parse_raw, Event, Result, MAX_EVENTS, RAW_SIZE};
use std::ffi::{OsStr, OsString};
use std::fs::File;
use std::hint::black_box;
use std::io::{self, Read, Write};
use std::time::Instant;

const MAGIC: &[u8; 4] = b"FGI1";
const HEADER: usize = 16;
const MAX_ROWS: usize = 1 << 20;
const QUERIES: usize = 256;

#[inline]
fn fingerprint(obs: u64) -> u32 {
    (obs.wrapping_mul(0x9e37_79b9_7f4a_7c15) >> 32) as u32
}

// Metadata dimensions are bounded before computing byte offsets. Even with
// one page per event, all lengths and row numbers fit in a u32.
fn dimensions(n: usize, page: usize) -> Result<(usize, usize)> {
    if !(1..=MAX_ROWS).contains(&n) || !(1..=MAX_EVENTS).contains(&page) {
        return Err("expected 1..1048576 events and page size 1..4096");
    }
    let pages = (n + page - 1) / page;
    Ok((pages, HEADER + 8 * n + 4 * (pages + 1)))
}

fn pack(rows: &[Event], page: usize) -> Result<Vec<u8>> {
    let n = rows.len();
    let (_, start) = dimensions(n, page)?;
    let pages = rows.chunks(page);
    let mut out = Vec::with_capacity(start + pages.len() * 34 + (n - pages.len()) * 8);
    out.extend_from_slice(MAGIC);
    for value in [n, page, pages.len()] {
        out.extend_from_slice(&(value as u32).to_le_bytes());
    }
    let mut pairs: Vec<_> = rows
        .iter()
        .enumerate()
        .map(|(i, e)| (fingerprint(e.observation), i as u32))
        .collect();
    pairs.sort_unstable();
    for (fp, index) in pairs {
        out.extend_from_slice(&fp.to_le_bytes());
        out.extend_from_slice(&index.to_le_bytes());
    }
    let mut offset = out.len();
    out.extend_from_slice(&(start as u32).to_le_bytes());
    out.resize(start, 0);
    for chunk in pages {
        out.extend_from_slice(&encode::<true>(chunk)?);
        offset += 4;
        let end = out.len() as u32;
        out[offset..offset + 4].copy_from_slice(&end.to_le_bytes());
    }
    Ok(out)
}

// Only used on validated, fixed-size metadata records.
#[inline]
fn word(bytes: &[u8], at: usize) -> u32 {
    u32::from_le_bytes(bytes[at..at + 4].try_into().unwrap())
}

struct Index<'a> {
    data: &'a [u8],
    pairs: &'a [u8],
    offsets: &'a [u8],
    count: usize,
    page: usize,
}

impl<'a> Index<'a> {
    // Borrow the directory directly. The transient permutation bitset is
    // released on return. Payload validation waits until a page is read.
    fn open(data: &'a [u8]) -> Result<Self> {
        if data.len() < HEADER || &data[..4] != MAGIC {
            return Err("bad FGI1 header");
        }
        let count = word(data, 4) as usize;
        let page = word(data, 8) as usize;
        let (pages, start) = dimensions(count, page)?;
        if word(data, 12) as usize != pages || data.len() < start {
            return Err("invalid directory size");
        }
        let pairs = &data[HEADER..HEADER + 8 * count];
        let offsets = &data[HEADER + 8 * count..start];
        let mut seen = vec![0u64; (count + 63) / 64];
        let mut prev = None;
        for entry in pairs.chunks_exact(8) {
            let fp = word(entry, 0);
            let row = word(entry, 4) as usize;
            if row >= count || prev >= Some((fp, row)) {
                return Err("out of order or invalid row");
            }
            let bit = 1u64 << (row & 63);
            if seen[row / 64] & bit != 0 {
                return Err("duplicate row");
            }
            seen[row / 64] |= bit;
            prev = Some((fp, row));
        }
        if word(offsets, 0) as usize != start || word(offsets, 4 * pages) as usize != data.len() {
            return Err("invalid page boundaries");
        }
        let mut begin = start;
        for p in 0..pages {
            let end = word(offsets, 4 * (p + 1)) as usize;
            let n = page.min(count - p * page);
            let block = data.get(begin..end).ok_or("invalid offset")?;
            if !(34..=34 + (n - 1) * 39).contains(&block.len())
                || u16::from_be_bytes([block[0], block[1]]) as usize != n
            {
                return Err("bad page length or count");
            }
            begin = end;
        }
        Ok(Self {
            data,
            pairs,
            offsets,
            count,
            page,
        })
    }

    fn decode_page(&self, p: usize) -> Result<Vec<Event>> {
        let begin = word(self.offsets, 4 * p) as usize;
        let end = word(self.offsets, 4 * (p + 1)) as usize;
        decode::<true>(&self.data[begin..end])
    }

    fn full(&self) -> Result<Vec<Event>> {
        let mut rows = Vec::with_capacity(self.count);
        for p in 0..self.offsets.len() / 4 - 1 {
            rows.extend(self.decode_page(p)?);
        }
        Ok(rows)
    }

    // Both cold and hot paths use precisely the same upper bound search.
    #[inline]
    fn find(
        &self,
        obs: u64,
        mut fetch: impl FnMut(usize) -> Result<Event>,
    ) -> Result<Option<Event>> {
        let fp = fingerprint(obs);
        let (mut lo, mut hi) = (0, self.count);
        while lo < hi {
            let mid = (lo + hi) / 2;
            if word(self.pairs, 8 * mid) <= fp {
                lo = mid + 1;
            } else {
                hi = mid;
            }
        }
        while lo > 0 {
            lo -= 1;
            if word(self.pairs, 8 * lo) != fp {
                break;
            }
            let event = fetch(word(self.pairs, 8 * lo + 4) as usize)?;
            if event.observation == obs {
                return Ok(Some(event));
            }
            if fingerprint(event.observation) != fp {
                return Err("fingerprint does not match page");
            }
        }
        Ok(None)
    }

    fn latest(&self, obs: u64) -> Result<(Option<Event>, usize)> {
        // Candidate row numbers decrease, so a collision can never take us
        // back to a page that was evicted. Keep at most one page per query.
        let mut last = None;
        let mut rows = Vec::new();
        let mut decoded = 0;
        let hit = self.find(obs, |i| {
            let p = i / self.page;
            if last != Some(p) {
                rows = self.decode_page(p)?;
                decoded += rows.len();
                last = Some(p);
            }
            Ok(rows[i % self.page])
        })?;
        Ok((hit, decoded))
    }

    fn hot(&self, obs: u64, rows: &[Event]) -> Result<Option<Event>> {
        self.find(obs, |i| Ok(rows[i]))
    }
}

// Match Go's SplitMix64(k) benchmark workload across periodic fixtures.
fn seek_sample(k: usize, n: usize) -> usize {
    let z = (k as u64).wrapping_add(0x9e3779b97f4a7c15);
    let z = (z ^ (z >> 30)).wrapping_mul(0xbf58476d1ce4e5b9);
    let z = (z ^ (z >> 27)).wrapping_mul(0x94d049bb133111eb);
    ((z ^ (z >> 31)) % n as u64) as usize
}

fn benchmark(rows: &[Event], page: usize, repeats: usize) -> Result<()> {
    if repeats == 0 {
        return Err("expected positive repeats");
    }
    let data = pack(rows, page)?;
    let index = Index::open(&data)?;
    let full = index.full()?;
    if full != rows {
        return Err("page verification failed");
    }
    let observations: [u64; QUERIES] = std::array::from_fn(|k| {
        let obs = rows[seek_sample(k, rows.len())].observation;
        if k % 4 == 3 {
            obs ^ (1u64 << 63)
        } else {
            obs
        }
    });
    let mut hits = 0;
    let mut decoded = 0;
    for &obs in &observations {
        let expected = rows.iter().rev().find(|e| e.observation == obs).copied();
        let (hit, count) = index.latest(obs)?;
        if hit != expected || index.hot(obs, &full)? != expected {
            return Err("lookup verification failed");
        }
        hits += usize::from(hit.is_some());
        decoded += count;
    }
    let mut pack_ns = Vec::new();
    let mut open_ns = Vec::new();
    let mut lookup_ns = Vec::new();
    let mut full_ns = Vec::new();
    let mut hot_ns = Vec::new();
    for pass in 0..=repeats {
        let start = Instant::now();
        let packed = black_box(pack(black_box(rows), page)?);
        let t_pack = start.elapsed().as_nanos();
        drop(packed);
        let start = Instant::now();
        black_box(Index::open(black_box(&data))?);
        let t_open = start.elapsed().as_nanos();
        let start = Instant::now();
        for &obs in black_box(&observations) {
            black_box(index.latest(obs)?);
        }
        let t_lookup = start.elapsed().as_nanos();
        let start = Instant::now();
        let unpacked = black_box(index.full()?);
        let t_full = start.elapsed().as_nanos();
        drop(unpacked);
        let start = Instant::now();
        for &obs in black_box(&observations) {
            black_box(index.hot(obs, &full)?);
        }
        let t_hot = start.elapsed().as_nanos();
        if pass > 0 {
            pack_ns.push(t_pack);
            open_ns.push(t_open);
            lookup_ns.push(t_lookup);
            full_ns.push(t_full);
            hot_ns.push(t_hot);
        }
    }
    println!(
        "{{\"events\":{},\"page\":{},\"bytes\":{},\"queries\":{},\"hits\":{},\"decoded\":{},\"pack_ns\":{:?},\"open_ns\":{:?},\"lookup_ns\":{:?},\"full_ns\":{:?},\"hot_ns\":{:?}}}",
        rows.len(),page,data.len(),QUERIES,hits,decoded,pack_ns,open_ns,lookup_ns,full_ns,hot_ns
    );
    Ok(())
}

fn input(path: &OsStr) -> Result<Vec<Event>> {
    let reader: Box<dyn Read> = if path == "-" {
        Box::new(io::stdin().lock())
    } else {
        Box::new(File::open(path).map_err(|_| "input open failed")?)
    };
    let mut raw = Vec::new();
    reader
        .take((RAW_SIZE * MAX_ROWS + 1) as u64)
        .read_to_end(&mut raw)
        .map_err(|_| "input read failed")?;
    if raw.len() > RAW_SIZE * MAX_ROWS {
        return Err("too many events");
    }
    parse_raw(&raw)
}

pub(super) fn run(cmd: &str, args: &[OsString]) -> Result<()> {
    let number = |x: &OsString| {
        x.to_str()
            .and_then(|s| s.parse().ok())
            .ok_or("invalid number")
    };
    match (cmd, args) {
        ("pack", [path, page]) => {
            let bytes = pack(&input(path)?, number(page)?)?;
            io::stdout()
                .lock()
                .write_all(&bytes)
                .map_err(|_| "output failed")
        }
        ("seekbench", [path, page, repeats]) => {
            benchmark(&input(path)?, number(page)?, number(repeats)?)
        }
        _ => Err("usage: faritime-rs pack FILE PAGE | seekbench FILE PAGE REPEATS"),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    // This multiplicative inverse hashes to the same high 32 bits as zero.
    const COLLISION: u64 = 0xf1de_83e1_9937_733d;

    fn event(time: u64, observation: u64) -> Event {
        Event {
            time,
            observation,
            decision: time,
            confidence: 0.5f64.to_bits(),
        }
    }

    #[test]
    fn latest_uses_row_order_and_verifies_collisions() {
        assert_eq!(fingerprint(COLLISION), fingerprint(0));
        let rows = [
            event(9, 0),
            event(10, 1),
            event(1, 0),
            event(2, COLLISION),
            event(3, COLLISION),
        ];
        for size in [1, 2] {
            let bytes = pack(&rows, size).unwrap();
            let idx = Index::open(&bytes).unwrap();
            assert_eq!(idx.full().unwrap(), rows);
            assert_eq!(idx.latest(0).unwrap(), (Some(rows[2]), 3));
            assert_eq!(idx.latest(COLLISION).unwrap(), (Some(rows[4]), 1));
            assert_eq!(idx.latest(2).unwrap(), (None, 0));
            assert_eq!(idx.hot(0, &rows).unwrap(), Some(rows[2]));
        }
        assert!(pack(&rows, 3).is_err()); // cross-page time reset now inside a page
        let bytes = pack(&rows[3..], 2).unwrap();
        assert_eq!(Index::open(&bytes).unwrap().latest(0).unwrap(), (None, 2));
    }

    #[test]
    fn rejects_malformed_directories_even_when_permutation_would_sort() {
        let rows = [event(0, 0), event(1, 1), event(2, 1)];
        let good = pack(&rows, 2).unwrap();
        for len in 0..good.len() {
            assert!(Index::open(&good[..len]).is_err());
        }
        let mut bad = good.clone();
        bad.push(0);
        assert!(Index::open(&bad).is_err());
        let directory = HEADER + 8 * rows.len();
        for (at, value) in [
            (0, 0),
            (4, u32::MAX),
            (8, 0),
            (12, 1),
            (HEADER + 4, 3), // out of bounds
            (HEADER + 4, 2), // ordered by fingerprint, but row 2 is present twice
            (HEADER, u32::MAX),
            (directory, 0),
            (directory + 4, u32::MAX),
            (directory + 8, 0),
        ] {
            let mut bad = good.clone();
            bad[at..at + 4].copy_from_slice(&value.to_le_bytes());
            assert!(Index::open(&bad).is_err(), "at byte {at}");
        }
        let mut bad = good;
        bad[directory + 12 + 1] = 1;
        assert!(Index::open(&bad).is_err());
    }

    #[test]
    fn page_validation_is_lazy_but_lookup_fails_closed() {
        let rows = [event(0, 1), event(1, 2)];
        let mut bytes = pack(&rows, 1).unwrap();
        let first = word(&bytes, HEADER + 8 * rows.len()) as usize;
        bytes[first + 26] ^= 0x80; // invalidate the first confidence
        let idx = Index::open(&bytes).unwrap();
        assert!(idx.latest(1).is_err());
        assert_eq!(idx.latest(2).unwrap(), (Some(rows[1]), 1));
        assert!(idx.full().is_err());

        let mut bytes = pack(&rows, 1).unwrap();
        bytes[first + 17] ^= 0x04; // valid page with wrong observation fingerprint
        let idx = Index::open(&bytes).unwrap();
        assert!(idx.latest(1).is_err());
    }

    #[test]
    fn single_row_layout_and_limits() {
        let rows = [event(0, 0)];
        let bytes = pack(&rows, 4096).unwrap();
        let mut expected = MAGIC.to_vec();
        for n in [1u32, 4096, 1, 0, 0, 32, 66] {
            expected.extend_from_slice(&n.to_le_bytes());
        }
        expected.extend_from_slice(&encode::<true>(&rows).unwrap());
        assert_eq!(bytes, expected);
        assert_eq!(
            Index::open(&bytes).unwrap().latest(0).unwrap(),
            (Some(rows[0]), 1)
        );
        assert!(pack(&[], 1).is_err());
        assert!(pack(&rows, 0).is_err());
        assert!(pack(&rows, 4097).is_err());
        assert!(dimensions(MAX_ROWS + 1, 1).is_err());
        assert!(dimensions(MAX_ROWS, 1).is_ok());
    }
}

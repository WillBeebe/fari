package timeline

import (
	"encoding/binary"
	"errors"
	"slices"
)

// MaxIndexRows bounds both the page directory and the fingerprint table.
const MaxIndexRows = 1 << 20

var errIndex = errors.New("invalid FGI1 index")

func fingerprint(observation uint64) uint32 {
	return uint32((observation * 0x9E3779B97F4A7C15) >> 32)
}

// Pack writes an FGI1 lookup table and independent V2 pages in insertion
// order. Timestamps may reset between pages, never inside one page.
func Pack(events []Event, page int) ([]byte, error) {
	return pack(events, page, false)
}

// PackV2 writes an FGI2 lookup table and independent V3 pages in insertion
// order, supporting 0..MaxIndexRows events and 1..MaxBlockV1 rows per page
// (Fari 2 / limits.V1.MemoryPageRows).
func PackV2(events []Event, page int) ([]byte, error) {
	return pack(events, page, true)
}

func pack(events []Event, page int, v2 bool) ([]byte, error) {
	n := len(events)
	maxPage, minRows, magic, hdr := MaxBlock, 1, "FGI1", 34
	if v2 {
		maxPage, minRows, magic, hdr = MaxBlockV1, 0, "FGI2", 36
	}
	if n < minRows || n > MaxIndexRows || page < 1 || page > maxPage {
		return nil, errIndex
	}
	pages := (n + page - 1) / page
	offsets := 16 + 8*n
	start := offsets + 4*(pages+1)
	data := make([]byte, start, start+8*n+hdr*pages)
	le := binary.LittleEndian
	copy(data, magic)
	le.PutUint32(data[4:], uint32(n))
	le.PutUint32(data[8:], uint32(page))
	le.PutUint32(data[12:], uint32(pages))
	// Sorting the composite key breaks ties by insertion order. On disk
	// each half is little endian, with the fingerprint first.
	keys := make([]uint64, n)
	for i, e := range events {
		keys[i] = uint64(fingerprint(e.Observation))<<32 | uint64(i)
	}
	slices.Sort(keys)
	for i, key := range keys {
		at := 16 + 8*i
		le.PutUint32(data[at:], uint32(key>>32))
		le.PutUint32(data[at+4:], uint32(key))
	}
	for p := range pages {
		lo := p * page
		var chunk []byte
		var err error
		if v2 {
			chunk, err = EncodeV3(events[lo:min(lo+page, n)])
		} else {
			chunk, err = EncodeV2(events[lo:min(lo+page, n)])
		}
		if err != nil {
			return nil, err
		}
		le.PutUint32(data[offsets+4*p:], uint32(len(data)))
		data = append(data, chunk...)
	}
	le.PutUint32(data[offsets+4*pages:], uint32(len(data)))
	return data, nil
}

// Index is a read-only view. The caller must keep the backing bytes intact
// throughout its lifetime. Independent queries may run concurrently.
type Index struct {
	data, pairs, offsets []byte
	n, page              int
	v2                   bool
}

// OpenIndex checks metadata and the row permutation, without decoding any
// events. Both FGI1 (v0, up to MaxBlock rows/page) and FGI2 (v1, up to
// MaxBlockV1 rows/page) are supported; FGI1/FGI2 rely on their enclosing
// storage for integrity. A damaged payload may remain undetected until a query
// reaches the affected page.
func OpenIndex(data []byte) (*Index, error) {
	if len(data) < 16 {
		return nil, errIndex
	}
	var v2 bool
	var maxPage, minRows, hdr int
	switch string(data[:4]) {
	case "FGI1":
		v2, maxPage, minRows, hdr = false, MaxBlock, 1, 34
	case "FGI2":
		v2, maxPage, minRows, hdr = true, MaxBlockV1, 0, 36
	default:
		return nil, errIndex
	}
	le := binary.LittleEndian
	n, page, pages := int(le.Uint32(data[4:])), int(le.Uint32(data[8:])), int(le.Uint32(data[12:]))
	if n < minRows || n > MaxIndexRows || page < 1 || page > maxPage || pages != (n+page-1)/page {
		return nil, errIndex
	}
	base := 16 + 8*n
	start := base + 4*(pages+1)
	if len(data) < start {
		return nil, errIndex
	}
	idx := &Index{data: data, pairs: data[16:base], offsets: data[base:start], n: n, page: page, v2: v2}
	if int(le.Uint32(idx.offsets)) != start {
		return nil, errIndex
	}
	prev := start
	for p := range pages {
		next := int(le.Uint32(idx.offsets[4*(p+1):]))
		count := min(n-p*page, page)
		if next < prev+hdr || next > len(data) || next > prev+hdr+39*(count-1) {
			return nil, errIndex
		}
		var pageCount uint32
		if v2 {
			pageCount = binary.BigEndian.Uint32(data[prev:])
		} else {
			pageCount = uint32(binary.BigEndian.Uint16(data[prev:]))
		}
		if pageCount != uint32(count) {
			return nil, errIndex
		}
		prev = next
	}
	if prev != len(data) {
		return nil, errIndex
	}
	seen := make([]uint64, (n+63)/64)
	var last uint64
	for i := range n {
		fp, row := idx.entry(i)
		key := uint64(fp)<<32 | uint64(row)
		if row < 0 || row >= n || i > 0 && key <= last {
			return nil, errIndex
		}
		mask := uint64(1) << (row % 64)
		if seen[row/64]&mask != 0 {
			return nil, errIndex
		}
		seen[row/64] |= mask
		last = key
	}
	return idx, nil
}

func (x *Index) Len() int { return x.n }

func (x *Index) entry(i int) (uint32, int) {
	pair := x.pairs[i*8:][:8]
	return binary.LittleEndian.Uint32(pair), int(binary.LittleEndian.Uint32(pair[4:]))
}

func (x *Index) decodePage(page int) ([]Event, error) {
	offsets := x.offsets[page*4:][:8]
	lo := int(binary.LittleEndian.Uint32(offsets))
	hi := int(binary.LittleEndian.Uint32(offsets[4:]))
	if x.v2 {
		return DecodeV3(x.data[lo:hi])
	}
	return DecodeV2(x.data[lo:hi])
}

// pageCache belongs to a reader, never to the immutable index. Page numbers
// restart in every frame, so both the index and page must match.
type pageCache struct {
	index *Index
	page  int
	rows  []Event
}

func (c *pageCache) load(x *Index, page int) ([]Event, int, error) {
	if c.index == x && c.page == page {
		return c.rows, 0, nil
	}
	rows, err := x.decodePage(page)
	if err != nil {
		return nil, 0, err
	}
	*c = pageCache{index: x, page: page, rows: rows}
	return rows, len(rows), nil
}

// Range returns owned rows in [lo, hi) and the number of events decoded,
// including any extra rows on the two boundary pages.
func (x *Index) Range(lo, hi int) ([]Event, int, error) {
	if lo < 0 || hi < lo || hi > x.n {
		return nil, 0, errIndex
	}
	out := make([]Event, hi-lo)
	work, err := x.copyRange(out, lo, &pageCache{})
	if err != nil {
		return nil, work, err
	}
	return out, work, nil
}

// copyRange fills dst from a validated range without exposing cached rows.
func (x *Index) copyRange(dst []Event, lo int, cache *pageCache) (int, error) {
	work := 0
	for len(dst) > 0 {
		rows, decoded, err := cache.load(x, lo/x.page)
		if err != nil {
			return work, err
		}
		work += decoded
		n := copy(dst, rows[lo%x.page:])
		dst = dst[n:]
		lo += n
	}
	return work, nil
}

// At decodes only the containing page of a zero-based row.
func (x *Index) At(row int) (Event, int, error) {
	if row < 0 || row >= x.n {
		return Event{}, 0, errIndex
	}
	rows, err := x.decodePage(row / x.page)
	if err != nil {
		return Event{}, 0, err
	}
	return rows[row%x.page], len(rows), nil
}

// Latest finds the last occurrence by insertion order. Every candidate is
// verified against the full 64-bit observation, including fingerprint ties.
// The third result counts decoded events, including nonmatching candidates.
func (x *Index) Latest(obs uint64) (Event, bool, int, error) {
	return x.latest(obs, 0, nil, &pageCache{})
}

// LatestFrom restricts lookup to row numbers in [start, Len()). Older
// occurrences cannot be returned even if they share a retained page.
func (x *Index) LatestFrom(obs uint64, start int) (Event, bool, int, error) {
	if start < 0 || start > x.n {
		return Event{}, false, 0, errIndex
	}
	return x.latest(obs, start, nil, &pageCache{})
}

// LatestHot runs the same search on a caller-owned full decode of this index.
// It provides a comparison with keeping the entire timeline resident.
func (x *Index) LatestHot(obs uint64, all []Event) (Event, bool, error) {
	if len(all) != x.n {
		return Event{}, false, errIndex
	}
	e, ok, _, err := x.latest(obs, 0, all, nil)
	return e, ok, err
}

func (x *Index) latest(obs uint64, start int, all []Event, cache *pageCache) (Event, bool, int, error) {
	target := fingerprint(obs)
	lo, hi := 0, x.n
	for lo < hi {
		mid := (lo + hi) / 2
		fp, _ := x.entry(mid)
		if fp <= target {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	work := 0
	for i := lo - 1; i >= 0; i-- {
		fp, row := x.entry(i)
		if fp != target || row < start {
			break
		}
		var e Event
		if all != nil {
			e = all[row]
		} else {
			// Candidates are ordered by row, so one page also covers all
			// collisions on that page within a single query.
			rows, decoded, err := cache.load(x, row/x.page)
			if err != nil {
				return Event{}, false, work, err
			}
			work += decoded
			e = rows[row%x.page]
		}
		if fingerprint(e.Observation) != target {
			return Event{}, false, work, errIndex
		}
		if e.Observation == obs {
			return e, true, work, nil
		}
	}
	return Event{}, false, work, nil
}

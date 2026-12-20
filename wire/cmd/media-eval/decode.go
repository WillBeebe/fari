package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"time"

	comlink "github.com/WillBeebe/comlink/media"
	"github.com/WillBeebe/nexum/v3/nex"
)

const (
	width      = 64
	height     = 36
	pixels     = width * height
	blockBytes = 320 * 2
)

type frame struct {
	pts, duration int64
	pos           string
	gray          []byte
}

type scene struct {
	rate   uint64
	frames [2]frame
}

func decode(ctx context.Context, program string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, program, args...)
	b, err := c.Output()
	if err != nil {
		return nil, fmt.Errorf("%s failed: %w", program, err)
	}
	return b, nil
}

// Use the same two presentation indices on both sides of the split.
// The stream supplies the actual PTS and duration of each sample.
func footage(ctx context.Context, path string) (scene, error) {
	var s scene
	meta, err := decode(ctx, "ffprobe", "-v", "error", "-select_streams", "v:0", "-read_intervals", "%+#64", "-show_entries", "stream=time_base:frame=pts,pkt_duration,duration,pkt_pos", "-of", "json", path)
	if err != nil {
		return s, err
	}
	var info struct {
		Streams []struct {
			Base string `json:"time_base"`
		}
		Frames []struct {
			PTS      *int64
			Duration int64
			Packet   int64  `json:"pkt_duration"`
			Pos      string `json:"pkt_pos"`
		}
	}
	if err = json.Unmarshal(meta, &info); err != nil {
		return s, err
	}
	if len(info.Streams) != 1 || len(info.Frames) < 31 {
		return s, errors.New("expected one video stream with at least 31 frames")
	}
	if _, err = fmt.Sscanf(info.Streams[0].Base, "1/%d", &s.rate); err != nil || s.rate == 0 || s.rate > 1e9 {
		return s, errors.New("unsupported time base")
	}
	data, err := decode(ctx, "ffmpeg", "-v", "error", "-threads", "1", "-i", path, "-map", "0:v:0", "-an", "-vf", `select=eq(n\,0)+eq(n\,30),scale=64:36`, "-frames:v", "2", "-fps_mode", "passthrough", "-pix_fmt", "gray", "-f", "rawvideo", "-")
	if err != nil {
		return s, err
	}
	if len(data) != 2*pixels {
		return s, errors.New("missing decoded frames")
	}
	for i, index := range []int{0, 30} {
		f := info.Frames[index]
		if f.Duration == 0 {
			f.Duration = f.Packet
		}
		if f.PTS == nil || *f.PTS < 0 || *f.PTS > int64(s.rate)*60 || f.Duration <= 0 || f.Duration > int64(s.rate) {
			return s, errors.New("invalid timestamp or duration")
		}
		if _, err := strconv.ParseUint(f.Pos, 10, 64); err != nil {
			return s, errors.New("missing packet position")
		}
		s.frames[i] = frame{*f.PTS, f.Duration, f.Pos, data[i*pixels : (i+1)*pixels]}
	}
	if s.frames[0].pts != 0 || s.frames[0].pts+s.frames[0].duration > s.frames[1].pts || bytes.Equal(s.frames[0].gray, s.frames[1].gray) {
		return s, errors.New("require distinct non-overlapping frames starting at zero")
	}
	return s, nil
}

type speech [2][]byte

// Choose quiet and accented blocks by squared energy. Inference independently
// measures the mean absolute amplitude of the verified Comlink delivery.
func excerpt(ctx context.Context, path string) (speech, error) {
	b, err := decode(ctx, "ffmpeg", "-v", "error", "-threads", "1", "-i", path, "-t", "2", "-ac", "1", "-ar", "16000", "-f", "s16le", "-")
	if err != nil {
		return speech{}, err
	}
	var pair speech
	var low, high uint64
	for i := 0; i+blockBytes <= len(b); i += blockBytes {
		block := b[i : i+blockBytes]
		var energy uint64
		for j := 0; j < len(block); j += 2 {
			v := int64(int16(binary.LittleEndian.Uint16(block[j:])))
			energy += uint64(v * v)
		}
		if i == 0 || energy < low {
			low = energy
			pair[0] = block
		}
		if i == 0 || energy > high {
			high = energy
			pair[1] = block
		}
	}
	if high == low {
		return speech{}, errors.New("need two distinct energy levels")
	}
	return pair, nil
}

func deliver(pair speech) ([2]uint64, error) {
	var levels [2]uint64
	id, err := nex.NewIdentity()
	if err != nil {
		return levels, err
	}
	pub, err := id.Public()
	if err != nil {
		return levels, err
	}
	track := nex.AudioTrack{Room: "eval", Track: "speech", Rate: 16000}
	mux, err := comlink.New(track.Room, 2)
	if err != nil {
		return levels, err
	}
	if err = mux.Subscribe("listener"); err != nil {
		return levels, err
	}
	if err = mux.Register("speaker", pub, track); err != nil {
		return levels, err
	}
	for i, p := range pair {
		pkt, err := nex.SignAudioFrame(id, track, uint64(i), p, time.Now())
		if err != nil {
			return levels, err
		}
		if err = mux.Publish("speaker", pkt); err != nil {
			return levels, err
		}
	}
	for i := range levels {
		pkt, ok := mux.Read("listener", "speaker")
		if !ok || len(pkt.PayloadBytes) != blockBytes {
			return levels, errors.New("missing Comlink frame")
		}
		if err = nex.VerifyPacket(pub, pkt); err != nil {
			return levels, err
		}
		for j := 0; j < blockBytes; j += 2 {
			v := int32(int16(binary.LittleEndian.Uint16(pkt.PayloadBytes[j:])))
			levels[i] += uint64(max(v, -v))
		}
		levels[i] /= 320
	}
	return levels, nil
}

package file

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

const (
	faribFixedHeaderLen = 32
	faribFrameHeaderLen = 40 // Kind(2) + Flags(2) + PayloadLen(4) + PayloadSHA256(32)
	faribFooterLen      = 32
	faribAllowedFlags   = FlagFaribHasUTF8 | FlagFaribPacked
)

func validateMetadata(m Metadata) error {
	if m.Schema != BinarySchema {
		return fmt.Errorf("%w: .farib metadata schema %q, want %q", ErrInvalidFormat, m.Schema, BinarySchema)
	}
	if err := validateTextField("metadata.content_type", m.ContentType, maxMetaTextBytes, true); err != nil {
		return err
	}
	if m.SourceSHA256 != "" {
		if err := validateSHA256Hex(m.SourceSHA256); err != nil {
			return fmt.Errorf("%w: metadata.source_sha256: %v", ErrInvalidFormat, err)
		}
	}
	if err := validateTextField("metadata.profile", m.Profile, maxMetaTextBytes, true); err != nil {
		return err
	}
	if err := validateTextField("metadata.codec", m.Codec, maxMetaTextBytes, true); err != nil {
		return err
	}
	return nil
}

func isValidFrameKind(kind uint16) bool {
	return kind >= FrameFariUTF8 && kind <= FrameRawBytes
}

// EncodeBinary deterministically encodes bf into the canonical .farib wire
// format ("FARIB1\x00\x01") with per-frame SHA-256 digests and a trailing
// whole-file SHA-256 footer.
func EncodeBinary(bf BinaryFile) ([]byte, error) {
	if bf.Flags&^faribAllowedFlags != 0 {
		return nil, fmt.Errorf("%w: .farib reserved flags set (0x%04x)", ErrInvalidFormat, bf.Flags)
	}
	if len(bf.Frames) == 0 || len(bf.Frames) > MaxFrames {
		return nil, fmt.Errorf("%w: .farib frame count %d outside [1, %d]", ErrInvalidFormat, len(bf.Frames), MaxFrames)
	}

	meta := bf.Metadata
	if meta.Schema == "" {
		meta.Schema = BinarySchema
	}
	if err := validateMetadata(meta); err != nil {
		return nil, err
	}
	metaBytes, err := json.Marshal(meta)
	if err != nil {
		return nil, fmt.Errorf("%w: marshal .farib metadata: %v", ErrInvalidFormat, err)
	}
	if len(metaBytes) == 0 || len(metaBytes) > MaxBinaryMetaBytes {
		return nil, fmt.Errorf("%w: .farib metadata length %d outside [1, %d]", ErrInvalidFormat, len(metaBytes), MaxBinaryMetaBytes)
	}

	frameHashes := make([][32]byte, len(bf.Frames))
	var uncompressedTotal uint64
	wireTotal := uint64(faribFixedHeaderLen + len(metaBytes) + faribFooterLen)

	for i, f := range bf.Frames {
		if !isValidFrameKind(f.Kind) {
			return nil, fmt.Errorf("%w: frame %d has invalid kind %d", ErrInvalidFormat, i, f.Kind)
		}
		if f.Flags != 0 {
			return nil, fmt.Errorf("%w: frame %d has non-zero reserved flags 0x%04x", ErrInvalidFormat, i, f.Flags)
		}
		if len(f.Payload) > MaxFrameBytes {
			return nil, fmt.Errorf("%w: frame %d payload length %d exceeds max %d", ErrInvalidFormat, i, len(f.Payload), MaxFrameBytes)
		}
		sum := sha256.Sum256(f.Payload)
		if f.PayloadSHA256 != "" && f.PayloadSHA256 != hex.EncodeToString(sum[:]) {
			return nil, fmt.Errorf("%w: frame %d payload_sha256 does not match payload bytes", ErrInvalidFormat, i)
		}
		frameHashes[i] = sum
		uncompressedTotal += uint64(len(f.Payload))
		if uncompressedTotal > MaxFileBytes {
			return nil, fmt.Errorf("%w: uncompressed total %d exceeds max %d", ErrInvalidFormat, uncompressedTotal, MaxFileBytes)
		}
		wireTotal += faribFrameHeaderLen + uint64(len(f.Payload))
		if wireTotal > MaxFileBytes {
			return nil, fmt.Errorf("%w: .farib total wire size %d exceeds max %d", ErrInvalidFormat, wireTotal, MaxFileBytes)
		}
	}

	out := make([]byte, wireTotal)
	copy(out[0:8], MagicFarib)
	binary.BigEndian.PutUint16(out[8:10], bf.Flags)
	binary.BigEndian.PutUint16(out[10:12], uint16(len(metaBytes)))
	binary.BigEndian.PutUint32(out[12:16], uint32(len(bf.Frames)))
	binary.BigEndian.PutUint64(out[16:24], bf.CreatedUnixNs)
	binary.BigEndian.PutUint64(out[24:32], uncompressedTotal)

	pos := faribFixedHeaderLen
	pos += copy(out[pos:], metaBytes)

	for i, f := range bf.Frames {
		binary.BigEndian.PutUint16(out[pos:pos+2], f.Kind)
		binary.BigEndian.PutUint16(out[pos+2:pos+4], 0)
		binary.BigEndian.PutUint32(out[pos+4:pos+8], uint32(len(f.Payload)))
		copy(out[pos+8:pos+40], frameHashes[i][:])
		pos += faribFrameHeaderLen
		pos += copy(out[pos:], f.Payload)
	}

	footer := sha256.Sum256(out[:pos])
	copy(out[pos:], footer[:])
	return out, nil
}

// DecodeBinary strictly parses and verifies a canonical .farib file.
func DecodeBinary(data []byte) (BinaryFile, error) {
	if len(data) < len(MagicFarib) || string(data[:8]) != MagicFarib {
		return BinaryFile{}, fmt.Errorf("%w: expected .farib magic", ErrInvalidMagic)
	}
	if len(data) > MaxFileBytes {
		return BinaryFile{}, fmt.Errorf("%w: .farib size %d exceeds max %d", ErrInvalidFormat, len(data), MaxFileBytes)
	}
	if len(data) < faribFixedHeaderLen+faribFooterLen {
		return BinaryFile{}, fmt.Errorf("%w: truncated .farib file", ErrInvalidFormat)
	}

	footerSum, err := verifyFooterSHA256(data)
	if err != nil {
		return BinaryFile{}, err
	}

	flags := binary.BigEndian.Uint16(data[8:10])
	if flags&^faribAllowedFlags != 0 {
		return BinaryFile{}, fmt.Errorf("%w: .farib reserved flags set (0x%04x)", ErrInvalidFormat, flags)
	}
	metaLen := int(binary.BigEndian.Uint16(data[10:12]))
	if metaLen == 0 || metaLen > MaxBinaryMetaBytes {
		return BinaryFile{}, fmt.Errorf("%w: .farib metadata length %d outside [1, %d]", ErrInvalidFormat, metaLen, MaxBinaryMetaBytes)
	}
	frameCount := binary.BigEndian.Uint32(data[12:16])
	if frameCount == 0 || frameCount > MaxFrames {
		return BinaryFile{}, fmt.Errorf("%w: .farib frame count %d outside [1, %d]", ErrInvalidFormat, frameCount, MaxFrames)
	}
	createdUnixNs := binary.BigEndian.Uint64(data[16:24])
	uncompressedTotal := binary.BigEndian.Uint64(data[24:32])
	if uncompressedTotal > MaxFileBytes {
		return BinaryFile{}, fmt.Errorf("%w: .farib uncompressed total %d exceeds max %d", ErrInvalidFormat, uncompressedTotal, MaxFileBytes)
	}

	bodyEnd := len(data) - faribFooterLen
	pos := faribFixedHeaderLen
	if pos+metaLen > bodyEnd {
		return BinaryFile{}, fmt.Errorf("%w: .farib metadata length %d exceeds file bounds", ErrInvalidFormat, metaLen)
	}
	meta, err := decodeStrictCanonicalJSON[Metadata](data[pos : pos+metaLen])
	if err != nil {
		return BinaryFile{}, err
	}
	if err := validateMetadata(meta); err != nil {
		return BinaryFile{}, err
	}
	pos += metaLen

	// Guard allocation against forged FrameCount claims before reading frames.
	if uint64(frameCount)*faribFrameHeaderLen > uint64(bodyEnd-pos) {
		return BinaryFile{}, fmt.Errorf("%w: .farib frame count %d exceeds remaining bytes", ErrInvalidFormat, frameCount)
	}

	frames := make([]Frame, frameCount)
	var sumPayloadLen uint64
	for i := uint32(0); i < frameCount; i++ {
		if pos+faribFrameHeaderLen > bodyEnd {
			return BinaryFile{}, fmt.Errorf("%w: truncated header for frame %d", ErrInvalidFormat, i)
		}
		kind := binary.BigEndian.Uint16(data[pos : pos+2])
		fflags := binary.BigEndian.Uint16(data[pos+2 : pos+4])
		plen := binary.BigEndian.Uint32(data[pos+4 : pos+8])
		wantHash := data[pos+8 : pos+40]
		pos += faribFrameHeaderLen

		if !isValidFrameKind(kind) {
			return BinaryFile{}, fmt.Errorf("%w: frame %d has invalid kind %d", ErrInvalidFormat, i, kind)
		}
		if fflags != 0 {
			return BinaryFile{}, fmt.Errorf("%w: frame %d has non-zero reserved flags 0x%04x", ErrInvalidFormat, i, fflags)
		}
		if plen > MaxFrameBytes {
			return BinaryFile{}, fmt.Errorf("%w: frame %d payload length %d exceeds max %d", ErrInvalidFormat, i, plen, MaxFrameBytes)
		}
		if pos+int(plen) > bodyEnd {
			return BinaryFile{}, fmt.Errorf("%w: truncated payload for frame %d", ErrInvalidFormat, i)
		}
		payload := append([]byte(nil), data[pos:pos+int(plen)]...)
		pos += int(plen)

		gotHash := sha256.Sum256(payload)
		if subtle.ConstantTimeCompare(gotHash[:], wantHash) != 1 {
			return BinaryFile{}, fmt.Errorf("%w: frame %d SHA-256 digest mismatch", ErrTampered, i)
		}
		sumPayloadLen += uint64(plen)
		if sumPayloadLen > MaxFileBytes {
			return BinaryFile{}, fmt.Errorf("%w: .farib cumulative payload length exceeds max %d", ErrInvalidFormat, MaxFileBytes)
		}

		frames[i] = Frame{
			Kind:          kind,
			Flags:         0,
			PayloadSHA256: hex.EncodeToString(gotHash[:]),
			Payload:       payload,
		}
	}

	if pos != bodyEnd {
		return BinaryFile{}, fmt.Errorf("%w: .farib has %d unexpected trailing bytes", ErrInvalidFormat, bodyEnd-pos)
	}
	if sumPayloadLen != uncompressedTotal {
		return BinaryFile{}, fmt.Errorf("%w: .farib uncompressed total mismatch (header=%d, actual=%d)", ErrInvalidFormat, uncompressedTotal, sumPayloadLen)
	}

	return BinaryFile{
		Flags:         flags,
		CreatedUnixNs: createdUnixNs,
		Metadata:      meta,
		Frames:        frames,
		FooterSHA256:  hex.EncodeToString(footerSum[:]),
	}, nil
}

// Command farifile encodes, decodes, signs, verifies, seals, opens, and
// inspects Fari v1 files (.fari, .farib, .faris, .farix) emitting
// agent-report/v1 JSON outputs.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/WillBeebe/fari/wire/file"
	"github.com/WillBeebe/nexum/v3/nex"
)

const (
	agentReportSchema = "agent-report/v1"
	projectName       = "farifile"

	statusOK    = "ok"
	statusError = "error"

	exitOK    = 0
	exitError = 1
)

type agentReport struct {
	Schema  string `json:"schema"`
	Project string `json:"project"`
	Status  string `json:"status"`
	Summary string `json:"summary"`
	Result  any    `json:"result"`
}

type stringListFlag []string

func (s *stringListFlag) String() string { return strings.Join(*s, ",") }
func (s *stringListFlag) Set(v string) error {
	if strings.TrimSpace(v) == "" {
		return errors.New("flag value must not be blank")
	}
	*s = append(*s, v)
	return nil
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, _ io.Writer) int {
	if len(args) == 0 {
		return emitError(stdout, "Missing subcommand. Run 'farifile help' for usage.", map[string]any{
			"usage": "farifile <encode|decode|sign|verify|seal|open|inspect|keygen|demo|help>",
		})
	}

	switch args[0] {
	case "help", "-h", "--help":
		writeUsage(stdout)
		return exitOK
	case "encode", "pack":
		return runEncode(args[0], args[1:], stdout)
	case "decode", "unpack":
		return runDecode(args[0], args[1:], stdout)
	case "sign":
		return runSign(args[1:], stdout)
	case "verify":
		return runVerify(args[1:], stdout)
	case "seal", "encrypt":
		return runSeal(args[0], args[1:], stdout)
	case "open", "decrypt":
		return runOpen(args[0], args[1:], stdout)
	case "inspect":
		return runInspect(args[1:], stdout)
	case "keygen":
		return runKeygen(args[1:], stdout)
	case "demo":
		return runDemo(args[1:], stdout)
	default:
		return emitError(stdout, fmt.Sprintf("Unknown subcommand %q. Run 'farifile help' for usage.", args[0]), map[string]any{
			"subcommand": args[0],
		})
	}
}

func runKeygen(args []string, stdout io.Writer) int {
	fs := flag.NewFlagSet("keygen", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	outPrivate := fs.String("out-private", "", "Output path for private identity JSON (0600)")
	outPublic := fs.String("out-public", "", "Output path for pinned public key JSON (0644)")
	label := fs.String("label", "", "Optional key label")
	force := fs.Bool("force", false, "Overwrite existing output files")
	pretty := fs.Bool("pretty", false, "Pretty-print JSON output")

	if err := fs.Parse(args); err != nil {
		return emitError(stdout, fmt.Sprintf("Invalid keygen flags: %v", err), map[string]any{"command": "keygen"})
	}
	if fs.NArg() != 0 {
		return emitError(stdout, "keygen accepts no positional arguments.", map[string]any{"command": "keygen"})
	}
	if strings.TrimSpace(*outPrivate) == "" || strings.TrimSpace(*outPublic) == "" {
		return emitError(stdout, "keygen requires both --out-private and --out-public.", map[string]any{"command": "keygen"})
	}

	priv, pub, err := generateKeyFiles(*label, time.Now().UTC())
	if err != nil {
		return emitError(stdout, fmt.Sprintf("Failed to generate keypair: %v", err), map[string]any{"command": "keygen"})
	}
	if err := writeKeyFiles(*outPrivate, *outPublic, priv, pub, *force); err != nil {
		return emitError(stdout, fmt.Sprintf("Failed to write keypair: %v", err), map[string]any{
			"command":     "keygen",
			"out_private": *outPrivate,
			"out_public":  *outPublic,
			"error_code":  classifyError(err),
		})
	}

	return emitReport(stdout, agentReport{
		Schema:  agentReportSchema,
		Project: projectName,
		Status:  statusOK,
		Summary: fmt.Sprintf("Generated Nexum identity %s and wrote private/public key files.", pub.PublicID[:12]),
		Result: map[string]any{
			"command":        "keygen",
			"label":          pub.Label,
			"public_id":      pub.PublicID,
			"ed25519_sha256": pub.Ed25519SHA256,
			"private_path":   *outPrivate,
			"public_path":    *outPublic,
			"created_at_utc": pub.CreatedAtUTC,
		},
	}, *pretty, exitOK)
}

func runEncode(cmdName string, args []string, stdout io.Writer) int {
	fs := flag.NewFlagSet(cmdName, flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	inPath := fs.String("in", "", "Input regular file path")
	outPath := fs.String("out", "", "Output .farib or .fari file path")
	format := fs.String("format", "", "Target format: farib (default) or fari")
	frameKind := fs.String("frame-kind", "", "Frame kind for .farib: fari-utf8|fari4-canon|packed1|timeline-gorilla|raw")
	contentType := fs.String("content-type", "", "Optional metadata content_type for .farib")
	sourceSHA := fs.String("source-sha256", "", "Optional metadata source_sha256 for .farib")
	profile := fs.String("profile", "", "Optional metadata profile for .farib")
	codec := fs.String("codec", "", "Optional metadata codec for .farib")
	createdUnixNs := fs.Uint64("created-unix-ns", 0, "Optional UTC Unix nanoseconds timestamp for .farib")
	packed := fs.Bool("packed", false, "Set FlagFaribPacked bit on .farib")
	canonicalize := fs.Bool("canonicalize", false, "Canonicalize UTF-8 .fari text before packing into .farib")
	force := fs.Bool("force", false, "Overwrite existing output file")
	pretty := fs.Bool("pretty", false, "Pretty-print JSON output")

	if err := fs.Parse(args); err != nil {
		return emitError(stdout, fmt.Sprintf("Invalid %s flags: %v", cmdName, err), map[string]any{"command": cmdName})
	}
	if fs.NArg() != 0 {
		return emitError(stdout, fmt.Sprintf("%s accepts no positional arguments.", cmdName), map[string]any{"command": cmdName})
	}
	if strings.TrimSpace(*inPath) == "" || strings.TrimSpace(*outPath) == "" {
		return emitError(stdout, fmt.Sprintf("%s requires both --in and --out.", cmdName), map[string]any{"command": cmdName})
	}

	raw, err := file.ReadFileSafe(*inPath, file.MaxFileBytes)
	if err != nil {
		return emitError(stdout, fmt.Sprintf("Failed to read input: %v", err), map[string]any{
			"command":    cmdName,
			"in":         *inPath,
			"error_code": classifyError(err),
		})
	}

	targetFmt := strings.ToLower(strings.TrimSpace(*format))
	if targetFmt == "" {
		if strings.EqualFold(filepath.Ext(*outPath), ".fari") {
			targetFmt = "fari"
		} else {
			targetFmt = "farib"
		}
	}

	switch targetFmt {
	case "fari":
		canon, sumHex, err := file.CanonicalizeFari(raw)
		if err != nil {
			return emitError(stdout, fmt.Sprintf("Failed to canonicalize .fari: %v", err), map[string]any{
				"command":    cmdName,
				"error_code": classifyError(err),
			})
		}
		if err := file.WriteFileSafe(*outPath, canon, 0o644, *force); err != nil {
			return emitError(stdout, fmt.Sprintf("Failed to write .fari output: %v", err), map[string]any{
				"command":    cmdName,
				"out":        *outPath,
				"error_code": classifyError(err),
			})
		}
		return emitReport(stdout, agentReport{
			Schema:  agentReportSchema,
			Project: projectName,
			Status:  statusOK,
			Summary: fmt.Sprintf("Canonicalized .fari (%d bytes, sha256 %s) to %s.", len(canon), sumHex[:12], filepath.Base(*outPath)),
			Result: map[string]any{
				"command": cmdName,
				"format":  "fari",
				"schema":  file.TextSchema,
				"in":      *inPath,
				"out":     *outPath,
				"sha256":  sumHex,
				"size":    len(canon),
			},
		}, *pretty, exitOK)

	case "farib":
		kind, err := parseFrameKind(*frameKind, *inPath)
		if err != nil {
			return emitError(stdout, err.Error(), map[string]any{"command": cmdName, "error_code": "invalid_format"})
		}
		payload := raw
		srcDigest := *sourceSHA
		if *canonicalize || (kind == file.FrameFariUTF8 && strings.EqualFold(filepath.Ext(*inPath), ".fari")) {
			canon, sumHex, err := file.CanonicalizeFari(raw)
			if err != nil {
				return emitError(stdout, fmt.Sprintf("Failed to canonicalize .fari frame: %v", err), map[string]any{
					"command":    cmdName,
					"error_code": classifyError(err),
				})
			}
			payload = canon
			if srcDigest == "" {
				srcDigest = sumHex
			}
		}

		var flags uint16
		if kind == file.FrameFariUTF8 {
			flags |= file.FlagFaribHasUTF8
		}
		if *packed || kind == file.FramePacked1 {
			flags |= file.FlagFaribPacked
		}
		ct := *contentType
		if ct == "" && kind == file.FrameFariUTF8 {
			ct = "text/vnd.fari"
		}

		bf := file.BinaryFile{
			Flags:         flags,
			CreatedUnixNs: *createdUnixNs,
			Metadata: file.Metadata{
				Schema:       file.BinarySchema,
				ContentType:  ct,
				SourceSHA256: srcDigest,
				Profile:      *profile,
				Codec:        *codec,
			},
			Frames: []file.Frame{
				{
					Kind:    kind,
					Flags:   0,
					Payload: payload,
				},
			},
		}
		encoded, err := file.EncodeBinary(bf)
		if err != nil {
			return emitError(stdout, fmt.Sprintf("Failed to encode .farib: %v", err), map[string]any{
				"command":    cmdName,
				"error_code": classifyError(err),
			})
		}
		if err := file.WriteFileSafe(*outPath, encoded, 0o644, *force); err != nil {
			return emitError(stdout, fmt.Sprintf("Failed to write .farib output: %v", err), map[string]any{
				"command":    cmdName,
				"out":        *outPath,
				"error_code": classifyError(err),
			})
		}
		wireSum := sha256.Sum256(encoded)
		footerHex := hex.EncodeToString(encoded[len(encoded)-32:])
		return emitReport(stdout, agentReport{
			Schema:  agentReportSchema,
			Project: projectName,
			Status:  statusOK,
			Summary: fmt.Sprintf("Encoded canonical .farib (%d bytes, footer %s) to %s.", len(encoded), footerHex[:12], filepath.Base(*outPath)),
			Result: map[string]any{
				"command":       cmdName,
				"format":        "farib",
				"schema":        file.BinarySchema,
				"in":            *inPath,
				"out":           *outPath,
				"wire_size":     len(encoded),
				"wire_sha256":   hex.EncodeToString(wireSum[:]),
				"footer_sha256": footerHex,
				"frame_count":   1,
				"frame_kind":    kind,
				"payload_size":  len(payload),
			},
		}, *pretty, exitOK)

	default:
		return emitError(stdout, fmt.Sprintf("Unsupported --format %q (want farib or fari).", targetFmt), map[string]any{"command": cmdName})
	}
}

func runDecode(cmdName string, args []string, stdout io.Writer) int {
	fs := flag.NewFlagSet(cmdName, flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	inPath := fs.String("in", "", "Input .farib or .fari file path")
	outPath := fs.String("out", "", "Optional output path to write extracted frame payload")
	frameIdx := fs.Int("frame", 0, "Zero-based frame index to extract when decoding .farib")
	force := fs.Bool("force", false, "Overwrite existing output file")
	pretty := fs.Bool("pretty", false, "Pretty-print JSON output")

	if err := fs.Parse(args); err != nil {
		return emitError(stdout, fmt.Sprintf("Invalid %s flags: %v", cmdName, err), map[string]any{"command": cmdName})
	}
	if fs.NArg() != 0 {
		return emitError(stdout, fmt.Sprintf("%s accepts no positional arguments.", cmdName), map[string]any{"command": cmdName})
	}
	if strings.TrimSpace(*inPath) == "" {
		return emitError(stdout, fmt.Sprintf("%s requires --in.", cmdName), map[string]any{"command": cmdName})
	}

	raw, err := file.ReadFileSafe(*inPath, file.MaxFileBytes)
	if err != nil {
		return emitError(stdout, fmt.Sprintf("Failed to read input: %v", err), map[string]any{
			"command":    cmdName,
			"in":         *inPath,
			"error_code": classifyError(err),
		})
	}

	if bytes.HasPrefix(raw, []byte(file.MagicFarib)) {
		bf, err := file.DecodeBinary(raw)
		if err != nil {
			return emitError(stdout, fmt.Sprintf("Failed to decode .farib: %v", err), map[string]any{
				"command":    cmdName,
				"in":         *inPath,
				"error_code": classifyError(err),
			})
		}
		if *frameIdx < 0 || *frameIdx >= len(bf.Frames) {
			return emitError(stdout, fmt.Sprintf("Frame index %d out of range [0, %d).", *frameIdx, len(bf.Frames)), map[string]any{
				"command":    cmdName,
				"error_code": "invalid_format",
			})
		}
		if strings.TrimSpace(*outPath) != "" {
			if err := file.WriteFileSafe(*outPath, bf.Frames[*frameIdx].Payload, 0o644, *force); err != nil {
				return emitError(stdout, fmt.Sprintf("Failed to write decoded frame: %v", err), map[string]any{
					"command":    cmdName,
					"out":        *outPath,
					"error_code": classifyError(err),
				})
			}
		}
		frameSummaries := make([]map[string]any, len(bf.Frames))
		for i, f := range bf.Frames {
			frameSummaries[i] = map[string]any{
				"index":          i,
				"kind":           f.Kind,
				"size":           len(f.Payload),
				"payload_sha256": f.PayloadSHA256,
			}
		}
		return emitReport(stdout, agentReport{
			Schema:  agentReportSchema,
			Project: projectName,
			Status:  statusOK,
			Summary: fmt.Sprintf("Decoded .farib (%d frame(s), footer %s).", len(bf.Frames), bf.FooterSHA256[:12]),
			Result: map[string]any{
				"command":         cmdName,
				"format":          "farib",
				"flags":           bf.Flags,
				"created_unix_ns": bf.CreatedUnixNs,
				"metadata":        bf.Metadata,
				"frames":          frameSummaries,
				"footer_sha256":   bf.FooterSHA256,
				"extracted_frame": *frameIdx,
				"out":             *outPath,
			},
		}, *pretty, exitOK)
	}

	canon, sumHex, err := file.CanonicalizeFari(raw)
	if err != nil {
		return emitError(stdout, fmt.Sprintf("Failed to decode input: %v", err), map[string]any{
			"command":    cmdName,
			"in":         *inPath,
			"error_code": classifyError(err),
		})
	}
	if strings.TrimSpace(*outPath) != "" {
		if err := file.WriteFileSafe(*outPath, canon, 0o644, *force); err != nil {
			return emitError(stdout, fmt.Sprintf("Failed to write canonical .fari: %v", err), map[string]any{
				"command":    cmdName,
				"out":        *outPath,
				"error_code": classifyError(err),
			})
		}
	}
	return emitReport(stdout, agentReport{
		Schema:  agentReportSchema,
		Project: projectName,
		Status:  statusOK,
		Summary: fmt.Sprintf("Validated canonical .fari (%d bytes, sha256 %s).", len(canon), sumHex[:12]),
		Result: map[string]any{
			"command": cmdName,
			"format":  "fari",
			"schema":  file.TextSchema,
			"sha256":  sumHex,
			"size":    len(canon),
			"out":     *outPath,
		},
	}, *pretty, exitOK)
}

func runSign(args []string, stdout io.Writer) int {
	fs := flag.NewFlagSet("sign", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	inPath := fs.String("in", "", "Input payload regular file")
	keyPath := fs.String("key", "", "Signer private key JSON file")
	outPath := fs.String("out", "", "Output .faris file path")
	contentKind := fs.String("content-kind", file.ContentKindRaw, "Content kind: fari|farib|raw|speculum-capsule|attestation")
	detached := fs.Bool("detached", false, "Produce a detached .faris signature")
	createdAtStr := fs.String("created-at", "", "Optional UTC RFC3339Nano creation timestamp")
	expiresAtStr := fs.String("expires-at", "", "Optional UTC RFC3339Nano expiry timestamp")
	expiresInStr := fs.String("expires-in", "", "Optional expiry duration from created-at (e.g. 24h)")
	retMode := fs.String("retention-mode", "", "Optional retention mode: ephemeral|standard|archival|pinned")
	minRetain := fs.String("min-retain-until", "", "Optional retention min_retain_until_utc")
	maxRetain := fs.String("max-retain-until", "", "Optional retention max_retain_until_utc")
	delAfterExp := fs.Bool("delete-after-expiry", false, "Set retention delete_after_expiry")
	var labelArgs stringListFlag
	fs.Var(&labelArgs, "label", "Optional key=value label (repeatable)")
	force := fs.Bool("force", false, "Overwrite existing output file")
	pretty := fs.Bool("pretty", false, "Pretty-print JSON output")

	if err := fs.Parse(args); err != nil {
		return emitError(stdout, fmt.Sprintf("Invalid sign flags: %v", err), map[string]any{"command": "sign"})
	}
	if fs.NArg() != 0 {
		return emitError(stdout, "sign accepts no positional arguments.", map[string]any{"command": "sign"})
	}
	if strings.TrimSpace(*inPath) == "" || strings.TrimSpace(*keyPath) == "" || strings.TrimSpace(*outPath) == "" {
		return emitError(stdout, "sign requires --in, --key, and --out.", map[string]any{"command": "sign"})
	}

	payload, err := file.ReadFileSafe(*inPath, file.MaxFileBytes)
	if err != nil {
		return emitError(stdout, fmt.Sprintf("Failed to read payload: %v", err), map[string]any{
			"command":    "sign",
			"in":         *inPath,
			"error_code": classifyError(err),
		})
	}
	signer, signerPub, err := loadPrivateKey(*keyPath)
	if err != nil {
		return emitError(stdout, fmt.Sprintf("Failed to load signer private key: %v", err), map[string]any{
			"command":    "sign",
			"key":        *keyPath,
			"error_code": classifyError(err),
		})
	}

	createdAt, expiresAt, err := parseLifecycleTimes(*createdAtStr, *expiresAtStr, *expiresInStr)
	if err != nil {
		return emitError(stdout, err.Error(), map[string]any{"command": "sign", "error_code": "invalid_format"})
	}
	retention, err := buildRetentionFlag(*retMode, *minRetain, *maxRetain, *delAfterExp)
	if err != nil {
		return emitError(stdout, err.Error(), map[string]any{"command": "sign", "error_code": "retention_violation"})
	}
	labels, err := parseLabels(labelArgs)
	if err != nil {
		return emitError(stdout, err.Error(), map[string]any{"command": "sign", "error_code": "invalid_format"})
	}

	signedBytes, err := file.Sign(signer, payload, file.SignOptions{
		ContentKind:  *contentKind,
		Detached:     *detached,
		CreatedAtUTC: createdAt,
		ExpiresAtUTC: expiresAt,
		Retention:    retention,
		Labels:       labels,
	})
	if err != nil {
		return emitError(stdout, fmt.Sprintf("Failed to sign .faris: %v", err), map[string]any{
			"command":    "sign",
			"error_code": classifyError(err),
		})
	}
	if err := file.WriteFileSafe(*outPath, signedBytes, 0o644, *force); err != nil {
		return emitError(stdout, fmt.Sprintf("Failed to write .faris output: %v", err), map[string]any{
			"command":    "sign",
			"out":        *outPath,
			"error_code": classifyError(err),
		})
	}

	summary, _ := file.Inspect(signedBytes)
	return emitReport(stdout, agentReport{
		Schema:  agentReportSchema,
		Project: projectName,
		Status:  statusOK,
		Summary: fmt.Sprintf("Signed .faris (%s, signer %s, %d bytes) to %s.", summary.ContentKind, signerPub.ID()[:12], len(signedBytes), filepath.Base(*outPath)),
		Result: map[string]any{
			"command":        "sign",
			"format":         "faris",
			"detached":       *detached,
			"out":            *outPath,
			"wire_size":      len(signedBytes),
			"signer_id":      summary.SignerID,
			"content_kind":   summary.ContentKind,
			"content_sha256": summary.ContentSHA256,
			"content_size":   summary.ContentSize,
			"created_at_utc": summary.CreatedAtUTC,
			"expires_at_utc": summary.ExpiresAtUTC,
			"footer_sha256":  summary.FooterSHA256,
		},
	}, *pretty, exitOK)
}

func runVerify(args []string, stdout io.Writer) int {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	inPath := fs.String("in", "", "Input .faris file path")
	keyPath := fs.String("key", "", "Pinned signer public key JSON file")
	payloadPath := fs.String("payload", "", "External payload path (required for detached .faris)")
	outPath := fs.String("out", "", "Optional output path to extract verified embedded payload")
	nowStr := fs.String("now", "", "Optional UTC RFC3339Nano verification timestamp")
	force := fs.Bool("force", false, "Overwrite existing output file")
	pretty := fs.Bool("pretty", false, "Pretty-print JSON output")

	if err := fs.Parse(args); err != nil {
		return emitError(stdout, fmt.Sprintf("Invalid verify flags: %v", err), map[string]any{"command": "verify"})
	}
	if fs.NArg() != 0 {
		return emitError(stdout, "verify accepts no positional arguments.", map[string]any{"command": "verify"})
	}
	if strings.TrimSpace(*inPath) == "" || strings.TrimSpace(*keyPath) == "" {
		return emitError(stdout, "verify requires --in and --key.", map[string]any{"command": "verify"})
	}

	raw, err := file.ReadFileSafe(*inPath, file.MaxFileBytes)
	if err != nil {
		return emitError(stdout, fmt.Sprintf("Failed to read .faris file: %v", err), map[string]any{
			"command":    "verify",
			"in":         *inPath,
			"error_code": classifyError(err),
		})
	}
	pinnedPub, err := loadPublicKey(*keyPath)
	if err != nil {
		return emitError(stdout, fmt.Sprintf("Failed to load pinned public key: %v", err), map[string]any{
			"command":    "verify",
			"key":        *keyPath,
			"error_code": classifyError(err),
		})
	}
	now, err := parseOptionalUTC(*nowStr)
	if err != nil {
		return emitError(stdout, fmt.Sprintf("Invalid --now timestamp: %v", err), map[string]any{"command": "verify", "error_code": "invalid_format"})
	}

	var sf file.SignedFile
	if strings.TrimSpace(*payloadPath) != "" {
		payload, err := file.ReadFileSafe(*payloadPath, file.MaxFileBytes)
		if err != nil {
			return emitError(stdout, fmt.Sprintf("Failed to read detached payload: %v", err), map[string]any{
				"command":    "verify",
				"payload":    *payloadPath,
				"error_code": classifyError(err),
			})
		}
		sf, err = file.VerifyDetached(raw, payload, pinnedPub, now)
		if err != nil {
			return emitError(stdout, fmt.Sprintf("Detached .faris verification failed: %v", err), map[string]any{
				"command":    "verify",
				"verified":   false,
				"detached":   true,
				"error_code": classifyError(err),
			})
		}
	} else {
		sf, err = file.VerifySigned(raw, pinnedPub, now)
		if err != nil {
			return emitError(stdout, fmt.Sprintf("Signed .faris verification failed: %v", err), map[string]any{
				"command":    "verify",
				"verified":   false,
				"detached":   false,
				"error_code": classifyError(err),
			})
		}
		if strings.TrimSpace(*outPath) != "" {
			if err := file.WriteFileSafe(*outPath, sf.Payload, 0o644, *force); err != nil {
				return emitError(stdout, fmt.Sprintf("Failed to write verified payload: %v", err), map[string]any{
					"command":    "verify",
					"out":        *outPath,
					"error_code": classifyError(err),
				})
			}
		}
	}

	return emitReport(stdout, agentReport{
		Schema:  agentReportSchema,
		Project: projectName,
		Status:  statusOK,
		Summary: fmt.Sprintf("Verified .faris signature from %s (%s, %d bytes).", sf.Header.SignerID[:12], sf.Header.ContentKind, sf.Header.ContentSize),
		Result: map[string]any{
			"command":        "verify",
			"verified":       true,
			"detached":       sf.Flags == file.FlagFarisDetached,
			"header":         sf.Header,
			"footer_sha256":  sf.FooterSHA256,
			"extracted_path": *outPath,
		},
	}, *pretty, exitOK)
}

func runSeal(cmdName string, args []string, stdout io.Writer) int {
	fs := flag.NewFlagSet(cmdName, flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	inPath := fs.String("in", "", "Input plaintext regular file")
	keyPath := fs.String("key", "", "Sender private key JSON file")
	outPath := fs.String("out", "", "Output .farix file path")
	contentKind := fs.String("content-kind", file.ContentKindRaw, "Inner .faris content kind: fari|farib|raw|speculum-capsule|attestation")
	createdAtStr := fs.String("created-at", "", "Optional UTC RFC3339Nano creation timestamp")
	expiresAtStr := fs.String("expires-at", "", "Optional UTC RFC3339Nano expiry timestamp")
	expiresInStr := fs.String("expires-in", "", "Optional expiry duration from created-at (e.g. 24h)")
	retMode := fs.String("retention-mode", "", "Optional retention mode: ephemeral|standard|archival|pinned")
	minRetain := fs.String("min-retain-until", "", "Optional retention min_retain_until_utc")
	maxRetain := fs.String("max-retain-until", "", "Optional retention max_retain_until_utc")
	delAfterExp := fs.Bool("delete-after-expiry", false, "Set retention delete_after_expiry")
	var recipientPaths stringListFlag
	fs.Var(&recipientPaths, "recipient", "Recipient public key JSON file (repeatable)")
	var labelArgs stringListFlag
	fs.Var(&labelArgs, "label", "Optional key=value label (repeatable)")
	force := fs.Bool("force", false, "Overwrite existing output file")
	pretty := fs.Bool("pretty", false, "Pretty-print JSON output")

	if err := fs.Parse(args); err != nil {
		return emitError(stdout, fmt.Sprintf("Invalid %s flags: %v", cmdName, err), map[string]any{"command": cmdName})
	}
	if fs.NArg() != 0 {
		return emitError(stdout, fmt.Sprintf("%s accepts no positional arguments.", cmdName), map[string]any{"command": cmdName})
	}
	if strings.TrimSpace(*inPath) == "" || strings.TrimSpace(*keyPath) == "" || strings.TrimSpace(*outPath) == "" || len(recipientPaths) == 0 {
		return emitError(stdout, fmt.Sprintf("%s requires --in, --key, --out, and at least one --recipient.", cmdName), map[string]any{"command": cmdName})
	}

	payload, err := file.ReadFileSafe(*inPath, file.MaxFileBytes)
	if err != nil {
		return emitError(stdout, fmt.Sprintf("Failed to read plaintext input: %v", err), map[string]any{
			"command":    cmdName,
			"in":         *inPath,
			"error_code": classifyError(err),
		})
	}
	sender, senderPub, err := loadPrivateKey(*keyPath)
	if err != nil {
		return emitError(stdout, fmt.Sprintf("Failed to load sender private key: %v", err), map[string]any{
			"command":    cmdName,
			"key":        *keyPath,
			"error_code": classifyError(err),
		})
	}
	recipients := make([]nex.Public, 0, len(recipientPaths))
	for _, rp := range recipientPaths {
		pub, err := loadPublicKey(rp)
		if err != nil {
			return emitError(stdout, fmt.Sprintf("Failed to load recipient key %s: %v", rp, err), map[string]any{
				"command":    cmdName,
				"recipient":  rp,
				"error_code": classifyError(err),
			})
		}
		recipients = append(recipients, pub)
	}

	createdAt, expiresAt, err := parseLifecycleTimes(*createdAtStr, *expiresAtStr, *expiresInStr)
	if err != nil {
		return emitError(stdout, err.Error(), map[string]any{"command": cmdName, "error_code": "invalid_format"})
	}
	retention, err := buildRetentionFlag(*retMode, *minRetain, *maxRetain, *delAfterExp)
	if err != nil {
		return emitError(stdout, err.Error(), map[string]any{"command": cmdName, "error_code": "retention_violation"})
	}
	labels, err := parseLabels(labelArgs)
	if err != nil {
		return emitError(stdout, err.Error(), map[string]any{"command": cmdName, "error_code": "invalid_format"})
	}

	farixBytes, err := file.Encrypt(sender, recipients, payload, file.EncryptOptions{
		ContentKind:  *contentKind,
		CreatedAtUTC: createdAt,
		ExpiresAtUTC: expiresAt,
		Retention:    retention,
		Labels:       labels,
	})
	if err != nil {
		return emitError(stdout, fmt.Sprintf("Failed to seal .farix: %v", err), map[string]any{
			"command":    cmdName,
			"error_code": classifyError(err),
		})
	}
	if err := file.WriteFileSafe(*outPath, farixBytes, 0o644, *force); err != nil {
		return emitError(stdout, fmt.Sprintf("Failed to write .farix output: %v", err), map[string]any{
			"command":    cmdName,
			"out":        *outPath,
			"error_code": classifyError(err),
		})
	}

	summary, _ := file.Inspect(farixBytes)
	return emitReport(stdout, agentReport{
		Schema:  agentReportSchema,
		Project: projectName,
		Status:  statusOK,
		Summary: fmt.Sprintf("Sealed .farix for %d recipient(s) from %s (%d bytes) to %s.", len(summary.RecipientIDs), senderPub.ID()[:12], len(farixBytes), filepath.Base(*outPath)),
		Result: map[string]any{
			"command":        cmdName,
			"format":         "farix",
			"cipher_suite":   file.CipherSuite,
			"out":            *outPath,
			"wire_size":      len(farixBytes),
			"sender_id":      summary.SignerID,
			"recipient_ids":  summary.RecipientIDs,
			"created_at_utc": summary.CreatedAtUTC,
			"expires_at_utc": summary.ExpiresAtUTC,
			"footer_sha256":  summary.FooterSHA256,
		},
	}, *pretty, exitOK)
}

func runOpen(cmdName string, args []string, stdout io.Writer) int {
	fs := flag.NewFlagSet(cmdName, flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	inPath := fs.String("in", "", "Input .farix file path")
	keyPath := fs.String("key", "", "Recipient private key JSON file")
	senderKeyPath := fs.String("sender-key", "", "Pinned sender public key JSON file")
	outPath := fs.String("out", "", "Output path for verified plaintext payload")
	nowStr := fs.String("now", "", "Optional UTC RFC3339Nano verification timestamp")
	force := fs.Bool("force", false, "Overwrite existing output file")
	pretty := fs.Bool("pretty", false, "Pretty-print JSON output")

	if err := fs.Parse(args); err != nil {
		return emitError(stdout, fmt.Sprintf("Invalid %s flags: %v", cmdName, err), map[string]any{"command": cmdName})
	}
	if fs.NArg() != 0 {
		return emitError(stdout, fmt.Sprintf("%s accepts no positional arguments.", cmdName), map[string]any{"command": cmdName})
	}
	if strings.TrimSpace(*inPath) == "" || strings.TrimSpace(*keyPath) == "" || strings.TrimSpace(*senderKeyPath) == "" {
		return emitError(stdout, fmt.Sprintf("%s requires --in, --key, and --sender-key.", cmdName), map[string]any{"command": cmdName})
	}

	raw, err := file.ReadFileSafe(*inPath, file.MaxFileBytes)
	if err != nil {
		return emitError(stdout, fmt.Sprintf("Failed to read .farix file: %v", err), map[string]any{
			"command":    cmdName,
			"in":         *inPath,
			"error_code": classifyError(err),
		})
	}
	recipient, recPub, err := loadPrivateKey(*keyPath)
	if err != nil {
		return emitError(stdout, fmt.Sprintf("Failed to load recipient private key: %v", err), map[string]any{
			"command":    cmdName,
			"key":        *keyPath,
			"error_code": classifyError(err),
		})
	}
	senderPub, err := loadPublicKey(*senderKeyPath)
	if err != nil {
		return emitError(stdout, fmt.Sprintf("Failed to load pinned sender public key: %v", err), map[string]any{
			"command":    cmdName,
			"sender_key": *senderKeyPath,
			"error_code": classifyError(err),
		})
	}
	now, err := parseOptionalUTC(*nowStr)
	if err != nil {
		return emitError(stdout, fmt.Sprintf("Invalid --now timestamp: %v", err), map[string]any{"command": cmdName, "error_code": "invalid_format"})
	}

	sf, ef, err := file.Decrypt(raw, recipient, senderPub, now)
	if err != nil {
		return emitError(stdout, fmt.Sprintf("Failed to open .farix: %v", err), map[string]any{
			"command":    cmdName,
			"verified":   false,
			"error_code": classifyError(err),
		})
	}
	if strings.TrimSpace(*outPath) != "" {
		if err := file.WriteFileSafe(*outPath, sf.Payload, 0o600, *force); err != nil {
			return emitError(stdout, fmt.Sprintf("Failed to write decrypted payload: %v", err), map[string]any{
				"command":    cmdName,
				"out":        *outPath,
				"error_code": classifyError(err),
			})
		}
	}

	return emitReport(stdout, agentReport{
		Schema:  agentReportSchema,
		Project: projectName,
		Status:  statusOK,
		Summary: fmt.Sprintf("Decrypted and verified .farix (%s, %d bytes) from %s for %s.", sf.Header.ContentKind, sf.Header.ContentSize, senderPub.ID()[:12], recPub.ID()[:12]),
		Result: map[string]any{
			"command":        cmdName,
			"verified":       true,
			"file_id":        ef.Header.FileID,
			"sender_id":      ef.Header.SenderID,
			"recipient_id":   recPub.ID(),
			"inner_header":   sf.Header,
			"footer_sha256":  ef.FooterSHA256,
			"extracted_path": *outPath,
		},
	}, *pretty, exitOK)
}

func runInspect(args []string, stdout io.Writer) int {
	fs := flag.NewFlagSet("inspect", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	inPath := fs.String("in", "", "Input Fari file (.fari, .farib, .faris, or .farix)")
	pretty := fs.Bool("pretty", false, "Pretty-print JSON output")

	if err := fs.Parse(args); err != nil {
		return emitError(stdout, fmt.Sprintf("Invalid inspect flags: %v", err), map[string]any{"command": "inspect"})
	}
	target := strings.TrimSpace(*inPath)
	if target == "" && fs.NArg() == 1 {
		target = strings.TrimSpace(fs.Arg(0))
	} else if fs.NArg() > 0 {
		return emitError(stdout, "inspect accepts either --in <path> or a single positional <path>.", map[string]any{"command": "inspect"})
	}
	if target == "" {
		return emitError(stdout, "inspect requires --in <path>.", map[string]any{"command": "inspect"})
	}

	raw, err := file.ReadFileSafe(target, file.MaxFileBytes)
	if err != nil {
		return emitError(stdout, fmt.Sprintf("Failed to read file: %v", err), map[string]any{
			"command":    "inspect",
			"in":         target,
			"error_code": classifyError(err),
		})
	}

	info, err := file.Inspect(raw)
	if err != nil {
		return emitError(stdout, fmt.Sprintf("Failed to inspect file: %v", err), map[string]any{
			"command":    "inspect",
			"in":         target,
			"error_code": classifyError(err),
		})
	}

	return emitReport(stdout, agentReport{
		Schema:  agentReportSchema,
		Project: projectName,
		Status:  statusOK,
		Summary: fmt.Sprintf("Inspected .%s (%s, %d wire bytes; cryptographic signature not verified).", info.Format, info.Schema, len(raw)),
		Result: map[string]any{
			"command":                "inspect",
			"in":                     target,
			"wire_size":              len(raw),
			"cryptographic_verified": false,
			"summary":                info,
		},
	}, *pretty, exitOK)
}

func runDemo(args []string, stdout io.Writer) int {
	fs := flag.NewFlagSet("demo", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	pretty := fs.Bool("pretty", false, "Pretty-print JSON output")

	if err := fs.Parse(args); err != nil {
		return emitError(stdout, fmt.Sprintf("Invalid demo flags: %v", err), map[string]any{"command": "demo"})
	}
	if fs.NArg() != 0 {
		return emitError(stdout, "demo accepts no positional arguments.", map[string]any{"command": "demo"})
	}

	rawFari := []byte("\xef\xbb\xbffari 1\r\na <say> \"hello\"\r\n")
	canon, v1Hash, err := file.CanonicalizeFari(rawFari)
	if err != nil {
		return emitError(stdout, fmt.Sprintf("Demo V1 failed: %v", err), map[string]any{"command": "demo"})
	}

	created := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	expires := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	midway := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	farib, err := file.EncodeBinary(file.BinaryFile{
		Flags:         file.FlagFaribHasUTF8,
		CreatedUnixNs: uint64(created.UnixNano()),
		Metadata:      file.Metadata{Schema: file.BinarySchema, ContentType: "text/vnd.fari", SourceSHA256: v1Hash},
		Frames:        []file.Frame{{Kind: file.FrameFariUTF8, Payload: canon}},
	})
	if err != nil {
		return emitError(stdout, fmt.Sprintf("Demo .farib encode failed: %v", err), map[string]any{"command": "demo"})
	}
	bf, err := file.DecodeBinary(farib)
	if err != nil {
		return emitError(stdout, fmt.Sprintf("Demo .farib decode failed: %v", err), map[string]any{"command": "demo"})
	}

	sender, err := nex.NewIdentity()
	if err != nil {
		return emitError(stdout, fmt.Sprintf("Demo sender keygen failed: %v", err), map[string]any{"command": "demo"})
	}
	senderPub, _ := sender.Public()
	r1, _ := nex.NewIdentity()
	r1Pub, _ := r1.Public()
	r2, _ := nex.NewIdentity()
	r2Pub, _ := r2.Public()
	r3, _ := nex.NewIdentity()

	faris, err := file.Sign(sender, canon, file.SignOptions{
		ContentKind:  file.ContentKindFari,
		CreatedAtUTC: created,
		ExpiresAtUTC: expires,
		Retention:    &file.RetentionPolicy{Mode: file.RetentionStandard, DeleteAfterExpiry: true},
	})
	if err != nil {
		return emitError(stdout, fmt.Sprintf("Demo .faris sign failed: %v", err), map[string]any{"command": "demo"})
	}
	if _, err := file.VerifySigned(faris, senderPub, midway); err != nil {
		return emitError(stdout, fmt.Sprintf("Demo .faris verify failed: %v", err), map[string]any{"command": "demo"})
	}

	farix, err := file.Encrypt(sender, []nex.Public{r1Pub, r2Pub}, canon, file.EncryptOptions{
		ContentKind:  file.ContentKindFari,
		CreatedAtUTC: created,
		ExpiresAtUTC: expires,
		Retention:    &file.RetentionPolicy{Mode: file.RetentionStandard, DeleteAfterExpiry: true},
	})
	if err != nil {
		return emitError(stdout, fmt.Sprintf("Demo .farix encrypt failed: %v", err), map[string]any{"command": "demo"})
	}
	sf1, ef1, err := file.Decrypt(farix, r1, senderPub, midway)
	if err != nil || !bytes.Equal(sf1.Payload, canon) {
		return emitError(stdout, fmt.Sprintf("Demo .farix decrypt(r1) failed: %v", err), map[string]any{"command": "demo"})
	}
	sf2, _, err := file.Decrypt(farix, r2, senderPub, midway)
	if err != nil || !bytes.Equal(sf2.Payload, canon) {
		return emitError(stdout, fmt.Sprintf("Demo .farix decrypt(r2) failed: %v", err), map[string]any{"command": "demo"})
	}

	negChecks := make(map[string]bool)
	_, _, errWrongRec := file.Decrypt(farix, r3, senderPub, midway)
	negChecks["wrong_recipient_rejected"] = errors.Is(errWrongRec, file.ErrRecipientNotFound)

	_, _, errExpired := file.Decrypt(farix, r1, senderPub, expires)
	negChecks["expired_rejected"] = errors.Is(errExpired, file.ErrExpired)

	_, _, errWrongSender := file.Decrypt(farix, r1, r2Pub, midway)
	negChecks["wrong_sender_rejected"] = errors.Is(errWrongSender, file.ErrSignatureInvalid)

	_, errDupRec := file.Encrypt(sender, []nex.Public{r1Pub, r1Pub}, canon, file.EncryptOptions{CreatedAtUTC: created})
	negChecks["duplicate_recipient_rejected"] = errors.Is(errDupRec, file.ErrInvalidFormat)

	tampered := append([]byte(nil), farix...)
	tampered[24] ^= 0x01
	_, _, errTampered := file.Decrypt(tampered, r1, senderPub, midway)
	negChecks["tampered_rejected"] = errors.Is(errTampered, file.ErrTampered)

	for k, ok := range negChecks {
		if !ok {
			return emitError(stdout, fmt.Sprintf("Demo negative security check %q failed", k), map[string]any{"command": "demo", "negative_checks": negChecks})
		}
	}

	return emitReport(stdout, agentReport{
		Schema:  agentReportSchema,
		Project: projectName,
		Status:  statusOK,
		Summary: fmt.Sprintf("Verified .fari (%s), .farib (%dB), .faris (%dB), .farix (%dB, 2 recipients), and %d/%d negative security checks offline.", v1Hash[:12], len(farib), len(faris), len(farix), len(negChecks), len(negChecks)),
		Result: map[string]any{
			"command":         "demo",
			"v1_sha256":       v1Hash,
			"farib_footer":    bf.FooterSHA256,
			"faris_wire_size": len(faris),
			"farix_file_id":   ef1.Header.FileID,
			"farix_wire_size": len(farix),
			"recipients":      len(ef1.Header.Recipients),
			"negative_checks": negChecks,
		},
	}, *pretty, exitOK)
}

func parseFrameKind(raw, inPath string) (uint16, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		if strings.EqualFold(filepath.Ext(inPath), ".fari") {
			return file.FrameFariUTF8, nil
		}
		return file.FrameRawBytes, nil
	case "fari-utf8", "1":
		return file.FrameFariUTF8, nil
	case "fari4-canon", "2":
		return file.FrameFari4Canon, nil
	case "packed1", "3":
		return file.FramePacked1, nil
	case "timeline-gorilla", "4":
		return file.FrameTimelineGorilla, nil
	case "raw", "5":
		return file.FrameRawBytes, nil
	default:
		return 0, fmt.Errorf("unsupported --frame-kind %q", raw)
	}
}

func parseOptionalUTC(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, nil
	}
	if !strings.HasSuffix(s, "Z") {
		return time.Time{}, fmt.Errorf("timestamp %q must end with 'Z' (UTC RFC3339Nano)", s)
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

func parseLifecycleTimes(createdStr, expiresAtStr, expiresInStr string) (time.Time, time.Time, error) {
	createdAt, err := parseOptionalUTC(createdStr)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("invalid --created-at: %w", err)
	}
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	if strings.TrimSpace(expiresAtStr) != "" && strings.TrimSpace(expiresInStr) != "" {
		return time.Time{}, time.Time{}, errors.New("--expires-at and --expires-in are mutually exclusive")
	}
	if strings.TrimSpace(expiresAtStr) != "" {
		exp, err := parseOptionalUTC(expiresAtStr)
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("invalid --expires-at: %w", err)
		}
		return createdAt, exp, nil
	}
	if strings.TrimSpace(expiresInStr) != "" {
		dur, err := time.ParseDuration(strings.TrimSpace(expiresInStr))
		if err != nil || dur <= 0 {
			return time.Time{}, time.Time{}, fmt.Errorf("invalid positive --expires-in duration %q", expiresInStr)
		}
		return createdAt, createdAt.Add(dur), nil
	}
	return createdAt, time.Time{}, nil
}

func buildRetentionFlag(mode, minUntil, maxUntil string, deleteAfterExpiry bool) (*file.RetentionPolicy, error) {
	mode = strings.TrimSpace(mode)
	minUntil = strings.TrimSpace(minUntil)
	maxUntil = strings.TrimSpace(maxUntil)
	if mode == "" && minUntil == "" && maxUntil == "" && !deleteAfterExpiry {
		return nil, nil
	}
	if mode == "" {
		return nil, errors.New("--retention-mode is required when retention flags are specified")
	}
	return &file.RetentionPolicy{
		Mode:              mode,
		MinRetainUntilUTC: minUntil,
		MaxRetainUntilUTC: maxUntil,
		DeleteAfterExpiry: deleteAfterExpiry,
	}, nil
}

func parseLabels(items []string) (map[string]string, error) {
	if len(items) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(items))
	for _, item := range items {
		k, v, ok := strings.Cut(item, "=")
		if !ok || strings.TrimSpace(k) == "" {
			return nil, fmt.Errorf("invalid --label %q (expected key=value)", item)
		}
		if _, dup := out[k]; dup {
			return nil, fmt.Errorf("duplicate --label key %q", k)
		}
		out[k] = v
	}
	return out, nil
}

func classifyError(err error) string {
	switch {
	case errors.Is(err, file.ErrInvalidMagic):
		return "invalid_magic"
	case errors.Is(err, file.ErrTampered):
		return "tampered"
	case errors.Is(err, file.ErrSignatureInvalid):
		return "signature_invalid"
	case errors.Is(err, file.ErrExpired):
		return "expired"
	case errors.Is(err, file.ErrRecipientNotFound):
		return "recipient_not_found"
	case errors.Is(err, file.ErrRetentionViolation):
		return "retention_violation"
	case errors.Is(err, file.ErrSignerMismatch):
		return "signer_mismatch"
	case errors.Is(err, file.ErrInvalidFormat):
		return "invalid_format"
	case errors.Is(err, os.ErrExist):
		return "file_exists"
	case errors.Is(err, os.ErrNotExist):
		return "not_found"
	default:
		return "error"
	}
}

func emitError(w io.Writer, summary string, result map[string]any) int {
	return emitReport(w, agentReport{
		Schema:  agentReportSchema,
		Project: projectName,
		Status:  statusError,
		Summary: summary,
		Result:  result,
	}, false, exitError)
}

func emitReport(w io.Writer, rep agentReport, pretty bool, exitCode int) int {
	var data []byte
	var err error
	if pretty {
		data, err = json.MarshalIndent(rep, "", "  ")
	} else {
		data, err = json.Marshal(rep)
	}
	if err != nil {
		fmt.Fprintf(w, "{\"schema\":%q,\"project\":%q,\"status\":%q,\"summary\":\"marshal report failed\",\"result\":{}}\n", agentReportSchema, projectName, statusError)
		return exitError
	}
	_, _ = w.Write(append(data, '\n'))
	return exitCode
}

func writeUsage(w io.Writer) {
	fmt.Fprintln(w, `farifile - canonical, signed, and multi-recipient encrypted Fari files (.fari, .farib, .faris, .farix)

Usage:
  farifile encode|pack    --in <file> --out <out.farib|out.fari> [--format farib|fari]
                          [--frame-kind fari-utf8|fari4-canon|packed1|timeline-gorilla|raw]
                          [--content-type <mime>] [--source-sha256 <hex>] [--profile <name>]
                          [--codec <name>] [--created-unix-ns <ns>] [--packed] [--canonicalize] [--force] [--pretty]
  farifile decode|unpack  --in <file.farib|file.fari> [--out <payload>] [--frame <idx>] [--force] [--pretty]
  farifile sign           --in <payload> --key <priv.json> --out <out.faris>
                          [--content-kind fari|farib|raw|speculum-capsule|attestation] [--detached]
                          [--created-at <utc>] [--expires-at <utc> | --expires-in <dur>]
                          [--retention-mode ephemeral|standard|archival|pinned] [--min-retain-until <utc>]
                          [--max-retain-until <utc>] [--delete-after-expiry] [--label k=v]... [--force] [--pretty]
  farifile verify         --in <file.faris> --key <pub.json> [--payload <file>] [--out <payload>]
                          [--now <utc>] [--force] [--pretty]
  farifile seal|encrypt   --in <payload> --key <sender-priv.json> --recipient <rec-pub.json>... --out <out.farix>
                          [--content-kind fari|farib|raw|speculum-capsule|attestation]
                          [--created-at <utc>] [--expires-at <utc> | --expires-in <dur>]
                          [--retention-mode ...] [--label k=v]... [--force] [--pretty]
  farifile open|decrypt   --in <file.farix> --key <rec-priv.json> --sender-key <sender-pub.json>
                          [--out <payload>] [--now <utc>] [--force] [--pretty]
  farifile inspect        --in <file> [--pretty]
  farifile keygen         --out-private <priv.json> --out-public <pub.json> [--label <name>] [--force] [--pretty]
  farifile demo           [--pretty]

Exit codes:
  0  Success (agent-report status "ok")
  1  Error / Verification failure (agent-report status "error")`)
}

package actor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/WillBeebe/fari/wire/link"
)

// SSH authenticates the machine and transports a private byte stream. The
// application protocol, including the snapshot, is entirely inside Comlink.
type pipes struct {
	io.ReadCloser
	io.WriteCloser
}

func (p pipes) Close() error { return errors.Join(p.WriteCloser.Close(), p.ReadCloser.Close()) }

func pipeFD(fd int) (*os.File, error) {
	copy, err := syscall.Dup(fd)
	if err != nil {
		return nil, err
	}
	syscall.CloseOnExec(copy)
	if err := syscall.SetNonblock(copy, true); err != nil {
		syscall.Close(copy)
		return nil, err
	}
	f := os.NewFile(uintptr(copy), "actor-pipe")
	if err := f.SetDeadline(time.Time{}); err != nil {
		f.Close()
		return nil, errors.New("expected a pollable worker pipe")
	}
	return f, nil
}
func workerPipes() (pipes, error) {
	in, err := pipeFD(0)
	if err != nil {
		return pipes{}, err
	}
	out, err := pipeFD(1)
	if err != nil {
		in.Close()
		return pipes{}, err
	}
	return pipes{in, out}, nil
}

var workerPath = regexp.MustCompile(`^/[a-zA-Z0-9._/-]+$`)

func validatePeer(spec, target string) error {
	alias, path, ok := strings.Cut(spec, "=")
	if !ok || alias != target || !actorName.MatchString(alias) {
		return fmt.Errorf("supply -peer %s=/absolute/worker", target)
	}
	if spec == "local=loopback" {
		return nil
	}
	// OpenSSH passes the remote command through a login shell. Never insert
	// untrusted shell text, a relative path, or options from Fari source.
	if !workerPath.MatchString(path) || filepath.Clean(path) != path || path == "/" {
		return errors.New("invalid actor worker path")
	}
	return nil
}

func (v actorVersion) channel(ctx context.Context, stream pipes, caller bool, digest string) (*link.Channel, error) {
	if v == actor64 {
		return link.OpenChannelV1(ctx, stream, caller, digest)
	}
	return link.OpenChannel(ctx, stream, caller, digest)
}

func launch(ctx context.Context, opts Options, target, digest string, version actorVersion) (*link.Channel, *exec.Cmd, error) {
	if err := validatePeer(opts.Peer, target); err != nil {
		return nil, nil, err
	}
	_, path, _ := strings.Cut(opts.Peer, "=")
	timeout := strconv.FormatInt(int64(opts.Timeout), 10) + "ns"
	var cmd *exec.Cmd
	if opts.Peer == "local=loopback" {
		exe, err := os.Executable()
		if err != nil {
			return nil, nil, err
		}
		cmd = exec.CommandContext(ctx, exe, "-worker", "-mailbox", filepath.Join(opts.Mailbox, "remote"), "-timeout", timeout)
	} else {
		cmd = exec.CommandContext(ctx, "ssh", "-T", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes", "-o", "ConnectTimeout=8", "-o", "ClearAllForwardings=yes", "-o", "ForwardAgent=no",
			target, path, "-worker", "-mailbox", path+".mailboxes", "-timeout", timeout)
	}
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return nil, nil, err
	}
	stream := pipes{out, in}
	if err = cmd.Start(); err != nil {
		stream.Close()
		return nil, nil, err
	}
	channel, err := version.channel(ctx, stream, true, digest)
	if err != nil {
		cmd.Wait()
		return nil, nil, err
	}
	return channel, cmd, nil
}

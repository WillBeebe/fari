package codegen

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// Use a private, loopback-only name server and two short-lived BEAM nodes.
// Leave this opt-in for builders that disallow opening a TCP listener.
func TestAsyncOTPDistribution(t *testing.T) {
	if os.Getenv("FARI_OTP_DISTRIBUTION") != "1" {
		t.Skip("set FARI_OTP_DISTRIBUTION=1 to run the two-node loopback test")
	}
	dir := t.TempDir()
	src, d := EmitAsyncErlang(checkTestModule(t, otpTestSource, spec.TargetGoLibrary), "sample")
	if d != nil {
		t.Fatal(d)
	}
	if err := os.WriteFile(filepath.Join(dir, "sample.erl"), src, 0600); err != nil {
		t.Fatal(err)
	}
	addr, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host, port, err := net.SplitHostPort(addr.Addr().String())
	addr.Close()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := func(program string, args ...string) *exec.Cmd {
		c := exec.CommandContext(ctx, program, args...)
		c.Dir = dir
		c.Env = append(os.Environ(), "HOME="+dir, "ERL_EPMD_PORT="+port)
		return c
	}
	if out, err := cmd("erlc", "-Werror", "sample.erl").CombinedOutput(); err != nil {
		t.Fatalf("erlc: %v %s", err, out)
	}
	epmd := cmd("epmd", "-address", host, "-port", port)
	if err := epmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = epmd.Wait() }()
	for i := 0; i < 80; i++ {
		if err := cmd("epmd", "-port", port, "-names").Run(); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	out, err := cmd("erl", "+S", "2:2", "-noshell", "-start_epmd", "false", "-name", "caller@127.0.0.1", "-kernel", "inet_dist_use_interface", "{127,0,0,1}", "-eval", `
  Args = ["+S","2:2","-start_epmd","false","-kernel","inet_dist_use_interface","{127,0,0,1}","-pa",filename:absname(".")],
  {ok,Peer,Node} = peer:start_link(#{name=>worker,host=>"127.0.0.1",longnames=>true,connection=>standard_io,args=>Args}),
  P = erpc:call(Node,fun() ->
      {ok,Worker} = sample:start_link(41,1),
      unlink(Worker),
      Worker
  end,3000),
  Read = #{id=>10,action=>'Read',enabled=>true,label=>#{key=><<"abc">>,text=><<195,169>>}},
  {error,not_local} = sample:send_request(P,Read),
  {reply,{ok,#{id:=41}}} = sample:request(P,Read,3000),
  ok = erpc:call(Node,sys,suspend,[P],3000),
  T = sample:request(P,Read#{action:='Store'},200),
  true = T =:= timeout orelse T =:= {error,uncertain},
  {error,overloaded} = sample:request(P,Read,3000),
  ok = erpc:call(Node,sys,resume,[P],3000),
  _ = sys:get_state(P,3000),
  {reply,{ok,#{id:=10}}} = sample:request(P,Read,3000),
  ok = peer:stop(Peer),
  {error,uncertain} = sample:request(P,Read,3000),
  halt().`).CombinedOutput()
	if err != nil {
		t.Fatalf("two-node OTP call: %v\n%s", err, out)
	}
}

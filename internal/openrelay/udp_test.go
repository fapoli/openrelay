package openrelay

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"net"
	"net/netip"
	"testing"
	"time"
)

func TestParsePacket_tooShort(t *testing.T) {
	for _, n := range []int{0, 1, 8} {
		_, err := parsePacket(make([]byte, n))
		if err == nil {
			t.Errorf("expected error for %d-byte packet", n)
		}
	}
}

func TestParsePacket_exactHeader(t *testing.T) {
	var msg [9]byte
	binary.BigEndian.PutUint32(msg[0:4], 0xDEADBEEF)
	copy(msg[4:8], []byte{0x01, 0x02, 0x03, 0x04})
	msg[8] = 0xFF

	pkt, err := parsePacket(msg[:])
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if pkt.sessionToken != 0xDEADBEEF {
		t.Errorf("sessionToken: got %x, want DEADBEEF", pkt.sessionToken)
	}
	if pkt.peerToken != hex.EncodeToString([]byte{0x01, 0x02, 0x03, 0x04}) {
		t.Errorf("peerToken: got %q", pkt.peerToken)
	}
	if pkt.targetIndex != 0xFF {
		t.Errorf("targetIndex: got %x, want FF", pkt.targetIndex)
	}
	if len(pkt.payload) != 0 {
		t.Errorf("expected empty payload, got %d bytes", len(pkt.payload))
	}
}

func TestParsePacket_withPayload(t *testing.T) {
	msg := make([]byte, 9+5)
	copy(msg[9:], []byte("hello"))

	pkt, err := parsePacket(msg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !bytes.Equal(pkt.payload, []byte("hello")) {
		t.Errorf("payload: got %q, want %q", pkt.payload, "hello")
	}
}

func TestBuildForwarded_prependsSenderIndex(t *testing.T) {
	out := buildForwarded(42, []byte("data"))
	if len(out) != 5 {
		t.Fatalf("expected 5 bytes, got %d", len(out))
	}
	if out[0] != 42 {
		t.Errorf("sender index: got %d, want 42", out[0])
	}
	if !bytes.Equal(out[1:], []byte("data")) {
		t.Errorf("payload: got %q, want %q", out[1:], "data")
	}
}

func TestBuildForwarded_emptyPayload(t *testing.T) {
	out := buildForwarded(0, nil)
	if len(out) != 1 {
		t.Fatalf("expected 1 byte, got %d", len(out))
	}
	if out[0] != 0 {
		t.Errorf("expected zero sender index")
	}
}

func TestListenRelay_portInUse(t *testing.T) {
	taken, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	defer taken.Close()
	if conn, err := ListenRelay(taken.LocalAddr().String()); err == nil {
		conn.Close()
		t.Error("expected error binding a port already in use")
	}
}

func TestPacketCommand(t *testing.T) {
	for _, tc := range []struct {
		payload []byte
		want    byte
		ok      bool
	}{
		{[]byte{0}, commandHeartbeat, true},
		{[]byte{1}, commandLeave, true},
		{nil, 0, false},
		{[]byte{2}, 0, false},
		{[]byte{2, 1, 2, 3, 4, 5, 6, 7, 8}, commandCheck, true},
		{[]byte{3}, 0, false},
		{[]byte{1, 0}, 0, false},
	} {
		got, ok := packet{payload: tc.payload}.command()
		if got != tc.want || ok != tc.ok {
			t.Errorf("payload %v: got %d, %t, want %d, %t", tc.payload, got, ok, tc.want, tc.ok)
		}
	}
}

func TestServeRelay_heartbeatThenLeave(t *testing.T) {
	ss := NewSessionStore(time.Minute, time.Minute)
	project := &Project{ID: "proj", MaxPeersPerSession: 2}
	joined, err := ss.quickJoin(project, quickJoinRequest{IP: netip.MustParseAddr("127.0.0.1")})
	if err != nil {
		t.Fatalf("setup: %v", err)
	}

	relay, err := ListenRelay("127.0.0.1:0")
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	defer relay.Close()
	go ServeRelay(ss, relay)

	client, err := net.Dial("udp", relay.LocalAddr().String())
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	defer client.Close()

	send := func(target byte, payload ...byte) {
		msg := binary.BigEndian.AppendUint32(nil, joined.SessionToken)
		peerToken, _ := hex.DecodeString(joined.PeerToken)
		msg = append(append(append(msg, peerToken...), target), payload...)
		if _, err := client.Write(msg); err != nil {
			t.Fatalf("send: %v", err)
		}
	}
	waitFor := func(what string, done func() bool) {
		t.Helper()
		for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			if done() {
				return
			}
		}
		t.Fatalf("timed out waiting for %s", what)
	}

	peerAddr := func() netip.AddrPort {
		ss.mu.RLock()
		defer ss.mu.RUnlock()
		sess := ss.sessions[joined.Code]
		if sess == nil {
			return netip.AddrPort{}
		}
		return sess.peers[joined.PeerToken].addr
	}

	send(relayTarget)
	send(relayTarget, 2)
	time.Sleep(50 * time.Millisecond)
	if peerAddr().IsValid() {
		t.Error("a packet to the relay without a valid command registered the peer")
	}
	send(broadcast, commandLeave)
	send(relayTarget, commandHeartbeat)
	waitFor("the heartbeat to register the peer", func() bool { return peerAddr().IsValid() })
	send(relayTarget, commandLeave)
	waitFor("the session to close", func() bool {
		_, err := ss.sessionInfo(joined.Code, "proj")
		return err != nil
	})
}

func TestServeRelay_addressCheck(t *testing.T) {
	ss := NewSessionStore(time.Minute, time.Minute)
	project := &Project{ID: "proj", MaxPeersPerSession: 2}
	joined, err := ss.quickJoin(project, quickJoinRequest{IP: netip.MustParseAddr("10.0.0.1")})
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	other, err := ss.quickJoin(project, quickJoinRequest{IP: netip.MustParseAddr("127.0.0.1")})
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	if other.Code != joined.Code {
		t.Fatal("setup: expected both peers in one session")
	}

	relay, err := ListenRelay("127.0.0.1:0")
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	defer relay.Close()
	go ServeRelay(ss, relay)

	dial := func() net.Conn {
		conn, err := net.Dial("udp", relay.LocalAddr().String())
		if err != nil {
			t.Fatalf("setup: %v", err)
		}
		t.Cleanup(func() { conn.Close() })
		return conn
	}
	send := func(conn net.Conn, peerToken string, target byte, payload ...byte) {
		token, _ := hex.DecodeString(peerToken)
		msg := append(binary.BigEndian.AppendUint32(nil, joined.SessionToken), token...)
		if _, err := conn.Write(append(append(msg, target), payload...)); err != nil {
			t.Fatalf("send: %v", err)
		}
	}
	receive := func(conn net.Conn, wait time.Duration) []byte {
		buf := make([]byte, 64)
		conn.SetReadDeadline(time.Now().Add(wait))
		n, _ := conn.Read(buf)
		return buf[:n]
	}
	const silence = 50 * time.Millisecond

	moved, thief, friend := dial(), dial(), dial()
	send(friend, other.PeerToken, relayTarget, commandHeartbeat)

	send(moved, joined.PeerToken, broadcast)
	if got := receive(moved, silence); len(got) != 0 {
		t.Errorf("an empty packet got an answer larger than itself: %v", got)
	}

	send(moved, joined.PeerToken, broadcast, 'x')
	check := receive(moved, 2*time.Second)
	if len(check) != 10 || check[0] != relayTarget || check[1] != commandCheck {
		t.Fatalf("expected an address check, got %v", check)
	}
	send(moved, joined.PeerToken, relayTarget, commandHeartbeat)
	if again := receive(moved, 2*time.Second); !bytes.Equal(again, check) {
		t.Errorf("expected the same number again, got %v, want %v", again, check)
	}

	send(thief, joined.PeerToken, relayTarget, check[1:]...)
	send(moved, other.PeerToken, relayTarget, check[1:]...)
	wrong := bytes.Clone(check[1:])
	wrong[8]++
	send(moved, joined.PeerToken, relayTarget, wrong...)
	send(friend, other.PeerToken, broadcast, 'a')
	if got := receive(moved, silence); len(got) != 0 {
		t.Errorf("a wrong answer verified the address: got %v", got)
	}
	if got := receive(friend, silence); len(got) != 0 {
		t.Errorf("a packet from an unverified address was forwarded: %v", got)
	}

	send(moved, joined.PeerToken, relayTarget, check[1:]...)
	send(moved, joined.PeerToken, broadcast, 'y')
	if got := receive(friend, 2*time.Second); !bytes.Equal(got, []byte{hostIndex, 'y'}) {
		t.Errorf("after the check: got %v, want the forwarded packet", got)
	}
	send(friend, other.PeerToken, broadcast, 'b')
	if got := receive(moved, 2*time.Second); !bytes.Equal(got, []byte{2, 'b'}) {
		t.Errorf("after the check: got %v, want the other peer's packet", got)
	}
}

package openrelay

import (
	"errors"
	"net/netip"
	"sync"
	"testing"
	"time"
)

var testIP = netip.MustParseAddr("10.0.0.1")

var testProject = &Project{ID: "proj", MaxPeersPerSession: 4}

func ap(s string) netip.AddrPort { return netip.MustParseAddrPort(s) }

func newTestSessions() *SessionStore {
	return NewSessionStore(5*time.Minute, 10*time.Second)
}

func createTestSession(t *testing.T, ss *SessionStore, code string) *CreateResult {
	t.Helper()
	r, err := ss.createSession(testProject, newSession{Code: code, Visibility: private, IP: testIP})
	if err != nil {
		t.Fatalf("createSession: %v", err)
	}
	return r
}

func TestCreateSession_success(t *testing.T) {
	ss := newTestSessions()
	r, err := ss.createSession(testProject, newSession{Code: "AAAAAA", Visibility: private, IP: testIP})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if r.Code != "AAAAAA" {
		t.Errorf("got code %q, want AAAAAA", r.Code)
	}
	if r.PeerIndex != 1 {
		t.Errorf("host peer index should be 1, got %d", r.PeerIndex)
	}
}

func TestCreateSession_autoGeneratesCode(t *testing.T) {
	ss := newTestSessions()
	r, err := ss.createSession(testProject, newSession{Visibility: private, IP: testIP})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(r.Code) != 6 {
		t.Errorf("expected 6-char code, got %q", r.Code)
	}
}

func TestCreateSession_conflict(t *testing.T) {
	ss := newTestSessions()
	createTestSession(t, ss, "AAAAAA")
	_, err := ss.createSession(testProject, newSession{Code: "AAAAAA", Visibility: private, IP: testIP})
	if err != errConflict {
		t.Errorf("expected errConflict, got %v", err)
	}
}

func TestJoinSession_success(t *testing.T) {
	ss := newTestSessions()
	created := createTestSession(t, ss, "AAAAAA")
	r, err := ss.joinSession("AAAAAA", "", "proj", testIP)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if r.SessionToken != created.SessionToken {
		t.Error("session token mismatch")
	}
	if r.PeerIndex != 2 {
		t.Errorf("expected peer index 2, got %d", r.PeerIndex)
	}
}

func TestJoinSession_sequentialIndices(t *testing.T) {
	ss := newTestSessions()
	createTestSession(t, ss, "AAAAAA")
	r1, _ := ss.joinSession("AAAAAA", "", "proj", testIP)
	r2, _ := ss.joinSession("AAAAAA", "", "proj", testIP)
	if r1.PeerIndex != 2 || r2.PeerIndex != 3 {
		t.Errorf("expected indices 2,3 got %d,%d", r1.PeerIndex, r2.PeerIndex)
	}
}

func TestJoinSession_wrongPassword(t *testing.T) {
	ss := newTestSessions()
	ss.createSession(testProject, newSession{Code: "AAAAAA", Password: "correct", Visibility: private, IP: testIP})
	_, err := ss.joinSession("AAAAAA", "wrong", "proj", testIP)
	if err != errNotFound {
		t.Errorf("expected errNotFound, got %v", err)
	}
}

func TestJoinSession_fullSession(t *testing.T) {
	ss := newTestSessions()
	createTestSession(t, ss, "AAAAAA") // host = 1 peer
	ss.joinSession("AAAAAA", "", "proj", testIP)
	ss.joinSession("AAAAAA", "", "proj", testIP)
	ss.joinSession("AAAAAA", "", "proj", testIP) // now at max (4)
	_, err := ss.joinSession("AAAAAA", "", "proj", testIP)
	if err != errNotFound {
		t.Errorf("expected errNotFound when full, got %v", err)
	}
}

func TestJoinSession_wrongProject(t *testing.T) {
	ss := newTestSessions()
	createTestSession(t, ss, "AAAAAA")
	_, err := ss.joinSession("AAAAAA", "", "other-proj", testIP)
	if err != errNotFound {
		t.Errorf("expected errNotFound for wrong project, got %v", err)
	}
}

func TestQuickJoin_joinsOpenPublicSession(t *testing.T) {
	ss := newTestSessions()
	created, _ := ss.createSession(testProject, newSession{Code: "AAAAAA", Visibility: public, IP: testIP})
	r, err := ss.quickJoin(testProject, quickJoinRequest{IP: testIP})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if r.Created {
		t.Error("expected Created=false when joining an existing session")
	}
	if r.Code != "AAAAAA" || r.SessionToken != created.SessionToken {
		t.Errorf("expected to join AAAAAA, got %+v", r)
	}
	if r.PeerIndex != 2 {
		t.Errorf("expected peer index 2, got %d", r.PeerIndex)
	}
}

func TestQuickJoin_createsWhenNoOpenSession(t *testing.T) {
	ss := newTestSessions()
	r, err := ss.quickJoin(testProject, quickJoinRequest{Label: "quick match"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !r.Created {
		t.Error("expected Created=true when no open session exists")
	}
	if r.PeerIndex != 1 {
		t.Errorf("expected peer index 1 for a newly created session, got %d", r.PeerIndex)
	}
	sessions := ss.publicSessions("proj")
	if len(sessions) != 1 || sessions[0].Label != "quick match" {
		t.Errorf("expected the created session to be public with the given label, got %+v", sessions)
	}
}

func TestQuickJoin_skipsFullPrivateAndPasswordProtectedSessions(t *testing.T) {
	ss := newTestSessions()
	ss.createSession(testProject, newSession{Code: "PRIV01", Visibility: private, IP: testIP})
	ss.createSession(testProject, newSession{Code: "PASS01", Visibility: public, Password: "secret1", IP: testIP})
	full, _ := ss.createSession(testProject, newSession{Code: "FULL01", Visibility: public, IP: testIP})
	for i := 0; i < testProject.MaxPeersPerSession-1; i++ {
		ss.joinSession(full.Code, "", "proj", testIP)
	}

	r, err := ss.quickJoin(testProject, quickJoinRequest{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !r.Created {
		t.Errorf("expected a fresh session since PRIV01/PASS01/FULL01 are all ineligible, got %+v", r)
	}
}

func TestQuickJoin_reusesLoneGhostAndReportsAlone(t *testing.T) {
	ss := newTestSessions()
	ghost, _ := ss.createSession(testProject, newSession{Code: "GHOST1", Visibility: public, IP: testIP})
	expirePeer(ss, "GHOST1", ghost.PeerToken) // creator went silent; session lingers, 0 live peers

	r, err := ss.quickJoin(testProject, quickJoinRequest{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if r.Code != "GHOST1" {
		t.Errorf("expected the empty ghost to be reused rather than a new session created, got %+v", r)
	}
	if r.Peers != 1 {
		t.Errorf("expected Peers=1 (caller is alone in the reused ghost), got %d", r.Peers)
	}
}

func TestQuickJoin_prefersFullestSessionWithLivePeers(t *testing.T) {
	ss := newTestSessions()
	ghost, _ := ss.createSession(testProject, newSession{Code: "GHOST2", Visibility: public, IP: testIP})
	expirePeer(ss, "GHOST2", ghost.PeerToken)                                                 // 0 live peers
	ss.createSession(testProject, newSession{Code: "ALIVE1", Visibility: public, IP: testIP}) // 1 live peer

	r, err := ss.quickJoin(testProject, quickJoinRequest{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if r.Created || r.Code != "ALIVE1" {
		t.Errorf("expected to join the fuller live session ALIVE1, not the ghost or a new one, got %+v", r)
	}
	if r.Peers != 2 {
		t.Errorf("expected Peers=2 after joining the live session, got %d", r.Peers)
	}
}

func TestQuickJoin_fillsFullestOfSeveralJoinable(t *testing.T) {
	ss := newTestSessions()                                                                   // testProject MaxPeersPerSession = 4
	ss.createSession(testProject, newSession{Code: "ONEPLR", Visibility: public, IP: testIP}) // 1 live
	ss.createSession(testProject, newSession{Code: "THREEP", Visibility: public, IP: testIP})
	ss.joinSession("THREEP", "", "proj", testIP)
	ss.joinSession("THREEP", "", "proj", testIP) // THREEP now 3 live, still room (max 4)

	r, err := ss.quickJoin(testProject, quickJoinRequest{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if r.Code != "THREEP" {
		t.Errorf("expected to fill the fuller session THREEP (3/4) before ONEPLR (1/4), got %+v", r)
	}
	if r.Peers != 4 {
		t.Errorf("expected Peers=4 after topping off THREEP, got %d", r.Peers)
	}
}

func TestQuickJoin_otherProjectSessionsIgnored(t *testing.T) {
	ss := newTestSessions()
	otherProject := &Project{ID: "other-proj", MaxPeersPerSession: 4}
	ss.createSession(otherProject, newSession{Code: "AAAAAA", Visibility: public, IP: testIP})

	r, err := ss.quickJoin(testProject, quickJoinRequest{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !r.Created || r.Code == "AAAAAA" {
		t.Errorf("expected a new session for proj, not the other project's AAAAAA, got %+v", r)
	}
}

func TestPublicSessions_filtersPrivate(t *testing.T) {
	ss := newTestSessions()
	ss.createSession(testProject, newSession{Code: "PUBL22", Label: "Open", Visibility: public, IP: testIP})
	ss.createSession(testProject, newSession{Code: "PRIV22", Visibility: private, IP: testIP})

	sessions := ss.publicSessions("proj")
	if len(sessions) != 1 || sessions[0].Code != "PUBL22" {
		t.Errorf("expected only PUBL22, got %+v", sessions)
	}
}

func TestPublicSessions_filtersOtherProjects(t *testing.T) {
	ss := newTestSessions()
	ss.createSession(testProject, newSession{Code: "PUBL22", Visibility: public, IP: testIP})
	ss.createSession(&Project{ID: "other", MaxPeersPerSession: 4}, newSession{Code: "PUBLA2", Visibility: public, IP: testIP})

	sessions := ss.publicSessions("proj")
	if len(sessions) != 1 || sessions[0].Code != "PUBL22" {
		t.Errorf("expected only proj's session, got %+v", sessions)
	}
}

func TestSessionInfo_notFound(t *testing.T) {
	ss := newTestSessions()
	_, err := ss.sessionInfo("XXXXXX", "proj")
	if err != errNotFound {
		t.Errorf("expected errNotFound, got %v", err)
	}
}

func TestCleanup_removesExpired(t *testing.T) {
	ss := newTestSessions()
	ss.sessionTTL = -1 // expire immediately
	createTestSession(t, ss, "AAAAAA")
	ss.Cleanup()
	if _, err := ss.sessionInfo("AAAAAA", "proj"); err == nil {
		t.Error("expected session to be removed after cleanup")
	}
}

// --- liveness (logical expiry, no Cleanup) ---

func expirePeer(ss *SessionStore, code, peerToken string) {
	ss.sessions[code].peers[peerToken].lastSeen = time.Now().Add(-ss.peerTimeout - time.Millisecond)
}

func expireSession(ss *SessionStore, code string) {
	ss.sessions[code].lastActivity = time.Now().Add(-ss.sessionTTL - time.Millisecond)
}

func TestCreateSession_perProjectPeerTimeoutOverridesStoreDefault(t *testing.T) {
	ss := newTestSessions() // store default peerTimeout is 10s
	fastProject := &Project{ID: "fast", MaxPeersPerSession: 4, PeerTimeout: 2 * time.Second}
	if _, err := ss.createSession(fastProject, newSession{Code: "AAAAAA", Visibility: private, IP: testIP}); err != nil {
		t.Fatalf("createSession: %v", err)
	}
	joined, err := ss.joinSession("AAAAAA", "", "fast", testIP)
	if err != nil {
		t.Fatalf("joinSession: %v", err)
	}
	// Stale by 3s: past the project's own 2s override, but well under the store's 10s default —
	// proving peerExpired reads the session's own timeout, not the store's.
	ss.sessions["AAAAAA"].peers[joined.PeerToken].lastSeen = time.Now().Add(-3 * time.Second)
	if n := ss.livePeerCount(ss.sessions["AAAAAA"], time.Now()); n != 1 {
		t.Errorf("expected the project's 2s override to have expired the joined peer, live count was %d", n)
	}
}

func TestJoinSession_largestSessionUsesEveryIndex(t *testing.T) {
	ss := newTestSessions()
	project := &Project{ID: "proj", MaxPeersPerSession: maxPeersLimit}
	host, err := ss.createSession(project, newSession{Code: "AAAAAA", Visibility: private, IP: testIP})
	if err != nil {
		t.Fatalf("createSession: %v", err)
	}
	var last *JoinResult
	for want := uint32(2); want <= 254; want++ {
		last, err = ss.joinSession("AAAAAA", "", "proj", testIP)
		if err != nil || last.PeerIndex != want {
			t.Fatalf("expected peer index %d, got %+v, %v", want, last, err)
		}
	}
	if _, err := ss.joinSession("AAAAAA", "", "proj", testIP); !errors.Is(err, errNotFound) {
		t.Errorf("expected errNotFound for peer 255, got %v", err)
	}

	ss.registerPeer(host.SessionToken, last.PeerToken, ap("10.0.0.1:2000"), relayTarget)
	r, _ := ss.registerPeer(host.SessionToken, host.PeerToken, ap("10.0.0.1:1000"), 254)
	if r == nil || len(r.Targets) != 1 || r.Targets[0] != ap("10.0.0.1:2000") {
		t.Errorf("expected only the peer at index 254, got %+v", r)
	}
}

func TestJoinSession_reusesLowestFreeIndex(t *testing.T) {
	ss := newTestSessions()
	createTestSession(t, ss, "AAAAAA")
	ss.joinSession("AAAAAA", "", "proj", testIP)          // 2
	r2, _ := ss.joinSession("AAAAAA", "", "proj", testIP) // 3
	ss.joinSession("AAAAAA", "", "proj", testIP)          // 4
	expirePeer(ss, "AAAAAA", r2.PeerToken)

	r, err := ss.joinSession("AAAAAA", "", "proj", testIP)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if r.PeerIndex != 3 {
		t.Errorf("expected reused index 3, got %d", r.PeerIndex)
	}
}

func TestJoinSession_expiredPeersDontCountTowardFull(t *testing.T) {
	ss := newTestSessions()
	createTestSession(t, ss, "AAAAAA")
	r1, _ := ss.joinSession("AAAAAA", "", "proj", testIP)
	ss.joinSession("AAAAAA", "", "proj", testIP)
	ss.joinSession("AAAAAA", "", "proj", testIP) // full (4)
	expirePeer(ss, "AAAAAA", r1.PeerToken)

	if _, err := ss.joinSession("AAAAAA", "", "proj", testIP); err != nil {
		t.Errorf("expected join to succeed after a peer expired, got %v", err)
	}
}

func TestJoinSession_expiredSession(t *testing.T) {
	ss := newTestSessions()
	createTestSession(t, ss, "AAAAAA")
	expireSession(ss, "AAAAAA")
	if _, err := ss.joinSession("AAAAAA", "", "proj", testIP); err != errNotFound {
		t.Errorf("expected errNotFound, got %v", err)
	}
}

func TestCreateSession_expiredCodeIsFree(t *testing.T) {
	ss := newTestSessions()
	old := createTestSession(t, ss, "AAAAAA")
	expireSession(ss, "AAAAAA")

	r, err := ss.createSession(testProject, newSession{Code: "AAAAAA", Visibility: private, IP: testIP})
	if err != nil {
		t.Fatalf("expected expired code to be reusable, got %v", err)
	}
	if _, ok := ss.tokens[old.SessionToken]; ok && old.SessionToken != r.SessionToken {
		t.Error("expected old session token to be removed")
	}
}

func TestActiveSessionCount_ignoresExpired(t *testing.T) {
	ss := newTestSessions()
	createTestSession(t, ss, "AAAAAA")
	createTestSession(t, ss, "BBBBBB")
	expireSession(ss, "AAAAAA")
	if n := ss.liveSessionCount("proj", time.Now()); n != 1 {
		t.Errorf("expected 1 active session, got %d", n)
	}
}

func TestPublicSessions_hidesExpired(t *testing.T) {
	ss := newTestSessions()
	ss.createSession(testProject, newSession{Code: "PUBL22", Visibility: public, IP: testIP})
	expireSession(ss, "PUBL22")
	if s := ss.publicSessions("proj"); len(s) != 0 {
		t.Errorf("expected no sessions, got %+v", s)
	}
}

func TestSessionInfo_expired(t *testing.T) {
	ss := newTestSessions()
	createTestSession(t, ss, "AAAAAA")
	expireSession(ss, "AAAAAA")
	if _, err := ss.sessionInfo("AAAAAA", "proj"); err != errNotFound {
		t.Errorf("expected errNotFound, got %v", err)
	}
}

func TestSessionInfo_countsOnlyLivePeers(t *testing.T) {
	ss := newTestSessions()
	createTestSession(t, ss, "AAAAAA")
	r1, _ := ss.joinSession("AAAAAA", "", "proj", testIP)
	expirePeer(ss, "AAAAAA", r1.PeerToken)
	info, _ := ss.sessionInfo("AAAAAA", "proj")
	if info.Peers != 1 {
		t.Errorf("expected 1 live peer, got %d", info.Peers)
	}
}

func TestRegisterPeer_expiredPeerNotTargeted(t *testing.T) {
	ss := newTestSessions()
	host := createTestSession(t, ss, "AAAAAA")
	p1, _ := ss.joinSession("AAAAAA", "", "proj", testIP)
	ss.registerPeer(host.SessionToken, p1.PeerToken, ap("10.0.0.1:2000"), broadcast)
	expirePeer(ss, "AAAAAA", p1.PeerToken)

	r, _ := ss.registerPeer(host.SessionToken, host.PeerToken, ap("10.0.0.1:1000"), broadcast)
	if r == nil || len(r.Targets) != 0 {
		t.Errorf("expected no targets, got %+v", r)
	}
}

func TestRegisterPeer_unicastSkipsExpiredDuplicateIndex(t *testing.T) {
	ss := newTestSessions()
	host := createTestSession(t, ss, "AAAAAA")
	old, _ := ss.joinSession("AAAAAA", "", "proj", testIP)
	ss.registerPeer(host.SessionToken, old.PeerToken, ap("10.0.0.1:2000"), broadcast)
	expirePeer(ss, "AAAAAA", old.PeerToken)
	repl, _ := ss.joinSession("AAAAAA", "", "proj", testIP) // reuses index 2
	ss.registerPeer(host.SessionToken, repl.PeerToken, ap("10.0.0.1:3000"), relayTarget)

	r, _ := ss.registerPeer(host.SessionToken, host.PeerToken, ap("10.0.0.1:1000"), 2)
	if r == nil || len(r.Targets) != 1 || r.Targets[0] != ap("10.0.0.1:3000") {
		t.Errorf("expected only the live peer at index 2, got %+v", r)
	}
}

func TestRegisterPeer_expiredSenderNotRevived(t *testing.T) {
	ss := newTestSessions()
	host := createTestSession(t, ss, "AAAAAA")
	expirePeer(ss, "AAAAAA", host.PeerToken)
	before := ss.sessions["AAAAAA"].peers[host.PeerToken].lastSeen

	if r, _ := ss.registerPeer(host.SessionToken, host.PeerToken, ap("10.0.0.1:1000"), broadcast); r != nil {
		t.Errorf("expected packet from expired peer to be dropped, got %+v", r)
	}
	if ss.sessions["AAAAAA"].peers[host.PeerToken].lastSeen != before {
		t.Error("expired peer was refreshed")
	}
}

func TestRegisterPeer_expiredSessionNotRevived(t *testing.T) {
	ss := newTestSessions()
	host := createTestSession(t, ss, "AAAAAA")
	expireSession(ss, "AAAAAA")
	before := ss.sessions["AAAAAA"].lastActivity

	if r, _ := ss.registerPeer(host.SessionToken, host.PeerToken, ap("10.0.0.1:1000"), broadcast); r != nil {
		t.Errorf("expected packet for expired session to be dropped, got %+v", r)
	}
	if ss.sessions["AAAAAA"].lastActivity != before {
		t.Error("expired session was refreshed")
	}
}

func TestRegisterPeer_heartbeatRefreshesWithoutForwarding(t *testing.T) {
	ss := newTestSessions()
	host := createTestSession(t, ss, "AAAAAA")
	p1, _ := ss.joinSession("AAAAAA", "", "proj", testIP)
	ss.registerPeer(host.SessionToken, p1.PeerToken, ap("10.0.0.1:2000"), broadcast)
	ss.sessions["AAAAAA"].peers[host.PeerToken].lastSeen = time.Now().Add(-5 * time.Second)

	r, _ := ss.registerPeer(host.SessionToken, host.PeerToken, ap("10.0.0.1:1000"), relayTarget)
	if r == nil || len(r.Targets) != 0 {
		t.Errorf("expected heartbeat to produce no targets, got %+v", r)
	}
	if time.Since(ss.sessions["AAAAAA"].peers[host.PeerToken].lastSeen) > time.Second {
		t.Error("heartbeat did not refresh lastSeen")
	}
}

func TestCleanup_removesExpiredPeers(t *testing.T) {
	ss := newTestSessions()
	createTestSession(t, ss, "AAAAAA")
	p1, _ := ss.joinSession("AAAAAA", "", "proj", testIP)
	expirePeer(ss, "AAAAAA", p1.PeerToken)
	ss.Cleanup()
	if _, ok := ss.sessions["AAAAAA"].peers[p1.PeerToken]; ok {
		t.Error("expected expired peer to be removed by cleanup")
	}
}

// --- uniqueness and limits ---

func sequence[T any](t *testing.T, target *func() T, vals ...T) {
	orig := *target
	t.Cleanup(func() { *target = orig })
	i := 0
	*target = func() T {
		v := vals[min(i, len(vals)-1)]
		i++
		return v
	}
}

func TestCreateSession_sessionTokenCollisionRetries(t *testing.T) {
	ss := newTestSessions()
	sequence(t, &randU32, 42, 42, 43)
	first := createTestSession(t, ss, "AAAAAA")
	second := createTestSession(t, ss, "BBBBBB")
	if first.SessionToken != 42 || second.SessionToken != 43 {
		t.Errorf("expected tokens 42,43 got %d,%d", first.SessionToken, second.SessionToken)
	}
	if ss.tokens[42] != "AAAAAA" {
		t.Errorf("first session lost its token: %q", ss.tokens[42])
	}
}

func TestCreateSession_sessionTokenExhausted(t *testing.T) {
	ss := newTestSessions()
	sequence(t, &randU32, 42)
	createTestSession(t, ss, "AAAAAA")
	if _, err := ss.createSession(testProject, newSession{Code: "BBBBBB", Visibility: private, IP: testIP}); err == nil {
		t.Error("expected error when no unique token can be generated")
	}
}

func TestJoinSession_peerTokenCollisionRetries(t *testing.T) {
	ss := newTestSessions()
	sequence(t, &randPeerToken, "aaaa0000", "aaaa0000", "bbbb0000")
	host := createTestSession(t, ss, "AAAAAA")
	r, err := ss.joinSession("AAAAAA", "", "proj", testIP)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if r.PeerToken == host.PeerToken {
		t.Fatal("joining peer got the host's token")
	}
	if p := ss.sessions["AAAAAA"].peers[host.PeerToken]; p == nil || p.index != 1 {
		t.Errorf("host peer was overwritten: %+v", p)
	}
}

func TestCreateSession_limitReached(t *testing.T) {
	ss := newTestSessions()
	ss.createSession(&Project{ID: "proj", MaxSessions: 1, MaxPeersPerSession: 4}, newSession{Code: "AAAAAA", Visibility: private, IP: testIP})
	if _, err := ss.createSession(&Project{ID: "proj", MaxSessions: 1, MaxPeersPerSession: 4}, newSession{Code: "BBBBBB", Visibility: private, IP: testIP}); err != errLimitReached {
		t.Errorf("expected errLimitReached, got %v", err)
	}
}

func TestCreateSession_limitHoldsUnderConcurrency(t *testing.T) {
	ss := newTestSessions()
	const limit, attempts = 5, 50
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok := 0
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := ss.createSession(&Project{ID: "proj", MaxSessions: limit, MaxPeersPerSession: 4}, newSession{Visibility: private, IP: testIP}); err == nil {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if ok != limit {
		t.Errorf("expected exactly %d sessions, got %d", limit, ok)
	}
}

// --- source IP binding ---

func TestRegisterPeer_rejectsOtherIP(t *testing.T) {
	ss := newTestSessions()
	host := createTestSession(t, ss, "AAAAAA")
	p := ss.sessions["AAAAAA"].peers[host.PeerToken]
	p.lastSeen = time.Now().Add(-5 * time.Second)
	before := p.lastSeen

	r, err := ss.registerPeer(host.SessionToken, host.PeerToken, ap("203.0.113.9:1000"), broadcast)
	if r != nil || !errors.Is(err, errIPMismatch) || err.Error() != "source IP does not match join IP: 10.0.0.1" {
		t.Errorf("expected errIPMismatch naming join IP %v, got %+v, %v", testIP, r, err)
	}
	if p.addr.IsValid() || p.lastSeen != before {
		t.Error("packet from a different IP changed the peer")
	}
}

func TestRegisterPeer_spoofedVictimGetsNoTraffic(t *testing.T) {
	ss := newTestSessions()
	host := createTestSession(t, ss, "AAAAAA")
	p1, _ := ss.joinSession("AAAAAA", "", "proj", testIP)
	// Attacker sends p1's first packet with the victim's IP as source.
	ss.registerPeer(host.SessionToken, p1.PeerToken, ap("198.51.100.7:4000"), relayTarget)

	r, _ := ss.registerPeer(host.SessionToken, host.PeerToken, ap("10.0.0.1:1000"), broadcast)
	if r == nil || len(r.Targets) != 0 {
		t.Errorf("expected no traffic towards the spoofed address, got %+v", r)
	}
}

func TestRegisterPeer_acceptsPortChange(t *testing.T) {
	ss := newTestSessions()
	host := createTestSession(t, ss, "AAAAAA")
	ss.registerPeer(host.SessionToken, host.PeerToken, ap("10.0.0.1:1000"), relayTarget)
	if r, _ := ss.registerPeer(host.SessionToken, host.PeerToken, ap("10.0.0.1:1001"), relayTarget); r == nil {
		t.Fatal("expected packet from same IP with a new port to be accepted")
	}
	if got := ss.sessions["AAAAAA"].peers[host.PeerToken].addr; got != ap("10.0.0.1:1001") {
		t.Errorf("expected address updated to new port, got %v", got)
	}
}

func TestRegisterPeer_acceptsIPv4MappedSource(t *testing.T) {
	ss := newTestSessions()
	host := createTestSession(t, ss, "AAAAAA")
	if r, _ := ss.registerPeer(host.SessionToken, host.PeerToken, ap("[::ffff:10.0.0.1]:1000"), relayTarget); r == nil {
		t.Error("expected IPv4-mapped IPv6 source to match the IPv4 join IP")
	}
}

func TestRegisterPeer_loopbackFamiliesMatch(t *testing.T) {
	v4 := netip.MustParseAddr("127.0.0.1")
	v6 := netip.MustParseAddr("::1")
	for _, tc := range []struct {
		name      string
		join, udp netip.Addr
		ok        bool
	}{
		{"join over IPv6, send over IPv4", v6, v4, true},
		{"join over IPv4, send over IPv6", v4, v6, true},
		{"join over loopback, send from another IP", v6, netip.MustParseAddr("10.0.0.1"), false},
		{"join from another IP, send over loopback", netip.MustParseAddr("10.0.0.1"), v4, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ss := NewSessionStore(time.Minute, time.Minute)
			c, err := ss.createSession(&Project{ID: "p", MaxPeersPerSession: 4}, newSession{IP: tc.join})
			if err != nil {
				t.Fatal(err)
			}
			_, err = ss.registerPeer(c.SessionToken, c.PeerToken, netip.AddrPortFrom(tc.udp, 5000), relayTarget)
			if tc.ok && err != nil {
				t.Errorf("expected packet to be accepted, got %v", err)
			}
			if !tc.ok && !errors.Is(err, errIPMismatch) {
				t.Errorf("expected errIPMismatch, got %v", err)
			}
		})
	}
}

func TestRemovePeer_lastPeerClosesSession(t *testing.T) {
	ss := newTestSessions()
	host := createTestSession(t, ss, "AAAAAA")

	if err := ss.removePeer(host.SessionToken, host.PeerToken, ap("10.0.0.1:1000")); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(ss.sessions) != 0 || len(ss.tokens) != 0 {
		t.Errorf("expected the session to be gone, got %d sessions and %d tokens", len(ss.sessions), len(ss.tokens))
	}
	if err := ss.removePeer(host.SessionToken, host.PeerToken, ap("10.0.0.1:1000")); err != errUnknownPeer {
		t.Errorf("leaving twice: got %v, want %v", err, errUnknownPeer)
	}
}

func TestRemovePeer_othersStayAndSlotIsFree(t *testing.T) {
	ss := newTestSessions()
	host := createTestSession(t, ss, "AAAAAA")
	p1, _ := ss.joinSession("AAAAAA", "", "proj", testIP)
	ss.registerPeer(host.SessionToken, host.PeerToken, ap("10.0.0.1:1000"), relayTarget)
	ss.registerPeer(host.SessionToken, p1.PeerToken, ap("10.0.0.1:2000"), relayTarget)

	if err := ss.removePeer(host.SessionToken, host.PeerToken, ap("10.0.0.1:1000")); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	r, err := ss.registerPeer(host.SessionToken, p1.PeerToken, ap("10.0.0.1:2000"), broadcast)
	if err != nil || len(r.Targets) != 0 {
		t.Errorf("expected the remaining peer to be alone, got %+v, %v", r, err)
	}
	if r, _ := ss.registerPeer(host.SessionToken, host.PeerToken, ap("10.0.0.1:1000"), broadcast); r != nil {
		t.Errorf("expected packets from a peer that left to be dropped, got %+v", r)
	}
	next, err := ss.joinSession("AAAAAA", "", "proj", testIP)
	if err != nil || next.PeerIndex != hostIndex {
		t.Errorf("expected the free slot %d, got %+v, %v", hostIndex, next, err)
	}
}

func TestRemovePeer_expiredPeersDontKeepSessionOpen(t *testing.T) {
	ss := newTestSessions()
	host := createTestSession(t, ss, "AAAAAA")
	p1, _ := ss.joinSession("AAAAAA", "", "proj", testIP)
	expirePeer(ss, "AAAAAA", p1.PeerToken)

	ss.removePeer(host.SessionToken, host.PeerToken, ap("10.0.0.1:1000"))
	if len(ss.sessions) != 0 {
		t.Error("expected the session to close when only expired peers are left")
	}
}

func TestRemovePeer_rejectsOtherIP(t *testing.T) {
	ss := newTestSessions()
	host := createTestSession(t, ss, "AAAAAA")

	if err := ss.removePeer(host.SessionToken, host.PeerToken, ap("10.9.9.9:1000")); !errors.Is(err, errIPMismatch) {
		t.Errorf("got %v, want %v", err, errIPMismatch)
	}
	if len(ss.sessions["AAAAAA"].peers) != 1 {
		t.Error("a packet from another IP removed the peer")
	}
}

func TestQuickJoin_afterLeavingCreatesNewSession(t *testing.T) {
	ss := newTestSessions()
	project := &Project{ID: "proj", MaxPeersPerSession: 2}
	first, _ := ss.quickJoin(project, quickJoinRequest{IP: testIP})
	ss.removePeer(first.SessionToken, first.PeerToken, ap("10.0.0.1:1000"))

	second, err := ss.quickJoin(project, quickJoinRequest{IP: testIP})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !second.Created || second.Peers != 1 || second.PeerIndex != hostIndex {
		t.Errorf("expected a new session as the only peer, got %+v", second)
	}
}

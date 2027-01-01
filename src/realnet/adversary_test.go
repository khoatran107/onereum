package realnet

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"onereum/src/block"
	cons "onereum/src/consensus"
	crypt "onereum/src/crypto"
	"onereum/src/network"
	"onereum/src/runtime"
	"onereum/src/state"
	"onereum/src/types"
)

// These Byzantine peers exist only in tests: the node binary has no attack code.
// They possess only their own private key and see no honest state or key.
type attackHeader = runtime.WireHeader
type attackBlock struct {
	header []byte
	body   []byte
	hash   types.Hash
	branch string
}
type faultyPeer struct {
	p        *process
	role     string
	ads      map[types.Hash]attackBlock
	incoming map[transfer]attackHeader
	branches map[string]types.Hash
	voted    bool
	replayed map[int]bool
	workload [][]types.Transaction
	begun    bool
}

func newFaultyPeer(p *process, role string) (localNode, error) {
	switch role {
	case "silent", "invalid", "transaction_replay", "equivocate":
	default:
		return nil, fmt.Errorf("unknown test role")
	}
	return &faultyPeer{p: p, role: role, ads: make(map[types.Hash]attackBlock), incoming: make(map[transfer]attackHeader), branches: make(map[string]types.Hash), replayed: make(map[int]bool), workload: make([][]types.Transaction, 1)}, nil
}
func (a *faultyPeer) Submit(types.Transaction) error {
	return network.Reject(fmt.Errorf("faulty test peer does not accept client input"))
}
func (a *faultyPeer) Ledger() []cons.Finalized       { return nil } // Faulty peers do not claim honest finality.
func (a *faultyPeer) StateRoot() (types.Hash, error) { return (state.State{}).Root(a.p.cfg.ChainID) }
func (a *faultyPeer) Start() error {
	a.p.Record(network.Event{Node: a.p.cfg.NodeID, Peer: -1, Event: "adversary_start", Reason: a.role})
	return nil // Begin the attack only after the real client transaction arrives.
}
func (a *faultyPeer) begin() error {
	if a.role == "silent" || a.p.cfg.NodeID != 0 {
		return nil
	}
	if a.role == "equivocate" {
		if err := a.makeBlock("A", false, false); err != nil {
			return err
		}
		if err := a.makeBlock("B", false, false); err != nil {
			return err
		}
	} else if err := a.makeBlock("A", a.role == "transaction_replay", a.role == "invalid"); err != nil {
		return err
	}
	return a.campaign()
}
func (a *faultyPeer) makeBlock(branch string, duplicate, badSignature bool) error {
	tx := a.workload[0][0]
	tx.Value = append([]byte(nil), tx.Value...)
	if branch == "B" {
		tx.Value = []byte("conflicting Byzantine value")
		var err error
		tx, err = crypt.SignTransaction(tx, a.p.key)
		if err != nil {
			return err
		}
	}
	b, err := block.Build(block.Context{ChainID: a.p.cfg.ChainID, Height: 1, Proposer: a.p.ids[0]}, state.State{}, []types.Transaction{tx}, a.p.key)
	if err != nil {
		return err
	}
	if duplicate {
		b.Body.Transactions = append(b.Body.Transactions, tx)
		b.Header.BodyHash, err = crypt.BodyHash(a.p.cfg.ChainID, b.Body)
		if err != nil {
			return err
		}
		// Sign the inconsistent candidate intentionally. Honest execution must
		// reject the repeated nonce rather than silently applying its prefix.
		b.Header, err = crypt.SignHeader(b.Header, a.p.key)
		if err != nil {
			return err
		}
	}
	p, err := cons.SignProposal(cons.Proposal{ChainID: a.p.cfg.ChainID, Height: 1, Proposer: a.p.ids[0], Block: b}, a.p.key)
	if err != nil {
		return err
	}
	if badSignature {
		p.Signature[0] ^= 1
	}
	body, err := json.Marshal(b.Body)
	if err != nil {
		return err
	}
	p.Block.Body = types.BlockBody{}
	header, err := json.Marshal(attackHeader{Proposal: &p})
	if err != nil {
		return err
	}
	hash, err := crypt.BlockHash(b.Header)
	if err != nil {
		return err
	}
	ref := crypt.HashBytes(header)
	a.ads[ref] = attackBlock{header, body, hash, branch}
	a.branches[branch] = hash
	return nil
}
func (a *faultyPeer) sendHeader(peer int, ref types.Hash, b attackBlock) error {
	return a.p.Send(peer, network.Message{Kind: network.Header, Ref: ref, Height: 1, Data: b.header})
}
func (a *faultyPeer) campaign() error {
	// Branch order is fixed; never iterate a map to select what a peer sees.
	for _, branch := range []string{"A", "B"} {
		for ref, b := range a.ads {
			if b.branch != branch {
				continue
			}
			for peer := 1; peer < len(a.p.ids); peer++ {
				if a.role == "equivocate" && peer >= 3 && ((peer <= 6) != (branch == "A")) {
					continue
				}
				if err := a.sendHeader(peer, ref, b); err != nil {
					return err
				}
			}
		}
	}
	if a.role == "invalid" {
		v, err := crypt.SignVote(types.Vote{ChainID: a.p.cfg.ChainID, Height: 1, Phase: types.Prevote, Validator: a.p.ids[0], BlockHash: a.branches["A"]}, a.p.key)
		if err != nil {
			return err
		}
		payload, err := crypt.CanonicalVoteBytes(v)
		if err != nil {
			return err
		}
		payload[5] = 'X'
		v.Signature = types.Signature(ed25519.Sign(a.p.key, payload))
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		a.p.Record(network.Event{Node: 0, Peer: -1, Event: "adversary_wrong_domain", Ref: v.BlockHash, Reason: string(data)})
		for peer := 1; peer < len(a.p.ids); peer++ {
			if err = a.p.Send(peer, network.Message{Kind: network.Vote, Ref: v.BlockHash, Height: 1, Data: data}); err != nil {
				return err
			}
		}
	}
	if a.role == "equivocate" && !a.voted {
		if err := a.voteBoth(); err != nil {
			return err
		}
	}
	// Bad proposers repeat their messages, not their effect on honest state.
	return a.p.Schedule(300, a.campaign)
}
func (a *faultyPeer) voteBoth() error {
	if len(a.branches) != 2 || a.voted {
		return nil
	}
	a.voted = true
	for peer := 3; peer < len(a.p.ids); peer++ {
		first, second := "A", "B"
		if peer >= 7 {
			first, second = second, first
		}
		for _, branch := range []string{first, second} {
			for _, phase := range []types.VotePhase{types.Prevote, types.Precommit} {
				v, err := crypt.SignVote(types.Vote{ChainID: a.p.cfg.ChainID, Height: 1, Phase: phase, Validator: a.p.ids[a.p.cfg.NodeID], BlockHash: a.branches[branch]}, a.p.key)
				if err != nil {
					return err
				}
				data, err := json.Marshal(v)
				if err != nil {
					return err
				}
				if err = a.p.Send(peer, network.Message{Kind: network.Vote, Ref: v.BlockHash, Height: 1, Data: data}); err != nil {
					return err
				}
				a.p.Record(network.Event{Node: a.p.cfg.NodeID, Peer: peer, Event: "adversary_vote", Packet: a.p.packet, Phase: uint8(phase), Ref: v.BlockHash, Reason: string(data)})
			}
		}
	}
	return nil
}
func (a *faultyPeer) Receive(packet network.Packet) error {
	if a.role == "silent" {
		return nil
	}
	switch packet.Kind {
	case network.Transaction:
		if a.p.cfg.NodeID != 0 || a.begun || a.role == "silent" {
			return nil
		}
		var tx types.Transaction
		if err := json.Unmarshal(packet.Data, &tx); err != nil {
			return err
		}
		if err := crypt.VerifyTransaction(a.p.cfg.ChainID, tx); err != nil {
			return network.Reject(err)
		}
		a.workload[0] = []types.Transaction{tx}
		a.begun = true
		return a.begin()
	case network.Request:
		if b, ok := a.ads[packet.Ref]; ok {
			return a.p.Send(packet.From, network.Message{Kind: network.Body, Ref: packet.Ref, Height: 1, Data: b.body})
		}
		return nil
	case network.Header:
		var h attackHeader
		if err := json.Unmarshal(packet.Data, &h); err != nil {
			return network.Reject(err)
		}
		if a.role == "transaction_replay" && h.Decision != nil && h.Decision.Block.Header.Height == 1 && !a.replayed[packet.From] {
			a.replayed[packet.From] = true
			for ref, b := range a.ads {
				if err := a.sendHeader(packet.From, ref, b); err != nil {
					return err
				}
				a.p.Record(network.Event{Node: a.p.cfg.NodeID, Peer: packet.From, Event: "adversary_transaction_replay", Ref: ref, Packet: a.p.packet})
			}
		}
		if a.role != "equivocate" || a.p.cfg.NodeID == 0 || h.Proposal == nil || h.Proposal.Height != 1 || h.Proposal.Round != 0 {
			return nil
		}
		if err := cons.VerifyProposal(a.p.cfg.ChainID, *h.Proposal); err != nil {
			return network.Reject(err)
		}
		a.incoming[transfer{packet.From, packet.Ref}] = h
		return a.p.AcceptHeader(packet.From, packet.Ref, 1, 0)
	case network.Body:
		if a.role != "equivocate" || a.p.cfg.NodeID == 0 {
			return nil
		}
		h, ok := a.incoming[transfer{packet.From, packet.Ref}]
		if !ok {
			return network.Reject(fmt.Errorf("unknown adversary transfer"))
		}
		var body types.BlockBody
		if err := json.Unmarshal(packet.Data, &body); err != nil {
			return network.Reject(err)
		}
		bh, err := crypt.BodyHash(a.p.cfg.ChainID, body)
		if err != nil {
			return err
		}
		if bh != h.Proposal.Block.Header.BodyHash {
			return network.Reject(fmt.Errorf("adversary body mismatch"))
		}
		known, err := crypt.BodyHash(a.p.cfg.ChainID, types.BlockBody{Transactions: a.workload[0]})
		if err != nil {
			return err
		}
		branch := "A"
		if bh != known {
			branch = "B"
		}
		hash, err := crypt.BlockHash(h.Proposal.Block.Header)
		if err != nil {
			return err
		}
		a.branches[branch] = hash
		return a.voteBoth()
	}
	return nil
}

// Real nodes on real sockets face up to f Byzantine peers: the honest ones must
// reject the attack, finalize one identical block 1 and apply its transaction once.
func TestByzantinePeersCannotBreakAgreement(t *testing.T) {
	for _, tc := range []struct {
		role     string
		faulty   int
		evidence []string // Reasons honest nodes must log while rejecting the attack.
	}{
		{"silent", 3, nil},
		{"invalid", 1, []string{`"Reason":"invalid proposal signature"`, `"Reason":"invalid signature"`}},
		{"transaction_replay", 1, []string{"nonce 1, expected 2"}},
		{"equivocate", 3, []string{"conflicting vote"}},
	} {
		t.Run(tc.role, func(t *testing.T) { runByzantineCluster(t, tc.role, tc.faulty, tc.evidence) })
	}
}

func runByzantineCluster(t *testing.T, role string, faulty int, evidence []string) {
	const n = 10
	dir := t.TempDir()
	addresses := reserveAddresses(t, 2*n)
	var peers []Peer
	var keys []ed25519.PrivateKey
	for i := 0; i < n; i++ {
		key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{byte(51 + i)}, 32)) // Public TEST-ONLY fixtures.
		keys = append(keys, key)
		peers = append(peers, Peer{Address: addresses[i], PublicKey: hex.EncodeToString(key[32:]), GossipAddress: addresses[n+i]})
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, n)
	running := 0
	stop := func() {
		cancel()
		for ; running > 0; running-- {
			if err := <-done; err != nil {
				t.Errorf("node stopped with an error: %v", err)
			}
		}
	}
	defer stop()
	var configs []Config
	for i := 0; i < n; i++ {
		keyPath := filepath.Join(dir, fmt.Sprintf("key-%d", i))
		if err := os.WriteFile(keyPath, []byte(hex.EncodeToString(keys[i])), 0600); err != nil {
			t.Fatal(err)
		}
		c := Config{ChainID: "byzantine-test", NodeID: i, F: 3, Peers: peers, PrivateKeyFile: keyPath, OutputDir: filepath.Join(dir, fmt.Sprintf("node-%d", i)), BaseTimeoutMS: 500, RetryMS: 200, QueueLimit: 2048, Trace: true}
		c.MinBlockTXs = 1
		c.MempoolTTLMS, c.AccountSlots, c.AccountQueue, c.GlobalSlots, c.GlobalQueue = 60_000, 16, 64, 1024, 256
		configs = append(configs, c)
		running++
		go func() {
			if i < faulty {
				done <- runWithNode(ctx, c, func(p *process) (localNode, error) { return newFaultyPeer(p, role) })
			} else {
				done <- Run(ctx, c)
			}
		}()
	}
	waitFor := func(what string, limit time.Duration, ready func() bool) {
		t.Helper()
		for until := time.Now().Add(limit); !ready(); time.Sleep(50 * time.Millisecond) {
			if time.Now().After(until) {
				t.Fatalf("timed out waiting for %s", what)
			}
		}
	}
	admin := func(i int) string {
		b, _ := os.ReadFile(filepath.Join(configs[i].OutputDir, "admin"))
		return string(b)
	}
	waitFor("nodes to listen", 10*time.Second, func() bool {
		for i := range configs {
			if admin(i) == "" {
				return false
			}
		}
		return true
	})
	// Node 0 owns the record, so an equivocating node 0 can sign a second valid value.
	owner := types.PublicKey(keys[0][32:])
	tx, err := crypt.SignTransaction(types.Transaction{ChainID: "byzantine-test", Sender: owner, TargetKey: hex.EncodeToString(owner[:]) + "/record", Value: []byte("client value"), Nonce: 1}, keys[0])
	if err != nil {
		t.Fatal(err)
	}
	submit, stopSubmit := context.WithTimeout(ctx, 5*time.Second)
	_, err = SubmitTransaction(submit, peers[n-1].Address, tx)
	stopSubmit()
	if err != nil {
		t.Fatal(err)
	}
	ledgerOf := func(i int) []cons.Finalized {
		response, err := http.Get("http://" + admin(i) + "/ledger")
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		var view struct{ Blocks []cons.Finalized }
		if err = json.NewDecoder(response.Body).Decode(&view); err != nil {
			t.Fatal(err)
		}
		return view.Blocks
	}
	waitFor("every honest node to finalize", 40*time.Second, func() bool {
		for i := faulty; i < n; i++ {
			if len(ledgerOf(i)) == 0 {
				return false
			}
		}
		return true
	})
	var want types.Hash
	for i := faulty; i < n; i++ {
		blocks := ledgerOf(i)
		hash, err := crypt.BlockHash(blocks[0].Block.Header)
		if err != nil {
			t.Fatal(err)
		}
		if i == faulty {
			want = hash
		}
		if hash != want {
			t.Fatalf("node %d finalized a conflicting block 1", i)
		}
		if len(blocks) != 1 || len(blocks[0].Block.Body.Transactions) != 1 {
			t.Fatalf("node %d applied the transaction more than once: %d blocks", i, len(blocks))
		}
		if role == "silent" && blocks[0].Round < uint64(faulty) {
			t.Fatalf("decided in round %d although its proposer is silent", blocks[0].Round)
		}
	}
	stop()
	var logs []byte
	for i := faulty; i < n; i++ {
		b, err := os.ReadFile(filepath.Join(configs[i].OutputDir, "events.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		logs = append(logs, b...)
	}
	for _, reason := range evidence {
		if !bytes.Contains(logs, []byte(reason)) {
			t.Errorf("no honest node logged %q", reason)
		}
	}
}

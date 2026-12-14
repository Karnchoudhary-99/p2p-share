package dht

import (
	"fmt"
	"strings"
	"testing"
)

func testIDHex(b byte) string {
	var id ID
	id[IDSize-1] = b
	return id.String()
}

func TestMessageRoundTrip(t *testing.T) {
	m := &Message{
		Type: MsgResponse, TxID: 42, ID: testIDHex(1),
		Token: "abc123", Peers: []string{"127.0.0.1:6881"},
	}
	m.SetContacts([]Contact{{ID: mustID(t, testIDHex(2)), Addr: "127.0.0.1:6882"}})
	raw, err := m.Encode()
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeMessage(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.TxID != 42 || got.Token != "abc123" || len(got.Peers) != 1 {
		t.Fatalf("decoded %+v", got)
	}
	contacts := got.Contacts()
	if len(contacts) != 1 || contacts[0].Addr != "127.0.0.1:6882" || contacts[0].ID != mustID(t, testIDHex(2)) {
		t.Fatalf("contacts %+v", contacts)
	}
	if got.SenderID() != mustID(t, testIDHex(1)) {
		t.Fatal("sender ID mismatch")
	}
}

func TestDecodeMessageRejectsMalformed(t *testing.T) {
	good := fmt.Sprintf(`{"type":"ping","tx":1,"id":%q}`, testIDHex(1))
	cases := map[string]string{
		"empty":          ``,
		"not json":       `{`,
		"trailing":       good + `{}`,
		"unknown field":  fmt.Sprintf(`{"type":"ping","tx":1,"id":%q,"evil":1}`, testIDHex(1)),
		"unknown type":   fmt.Sprintf(`{"type":"explode","tx":1,"id":%q}`, testIDHex(1)),
		"zero sender":    fmt.Sprintf(`{"type":"ping","tx":1,"id":%q}`, strings.Repeat("00", IDSize)),
		"bad sender":     `{"type":"ping","tx":1,"id":"xyz"}`,
		"find_node key":  fmt.Sprintf(`{"type":"find_node","tx":1,"id":%q}`, testIDHex(1)),
		"get_peers root": fmt.Sprintf(`{"type":"get_peers","tx":1,"id":%q,"root":"zz"}`, testIDHex(1)),
		"announce port":  fmt.Sprintf(`{"type":"announce_peer","tx":1,"id":%q,"root":%q,"port":0,"token":"t"}`, testIDHex(1), testIDHex(9)),
		"announce token": fmt.Sprintf(`{"type":"announce_peer","tx":1,"id":%q,"root":%q,"port":6881}`, testIDHex(1), testIDHex(9)),
		"bad peer addr":  fmt.Sprintf(`{"type":"response","tx":1,"id":%q,"peers":["nope"]}`, testIDHex(1)),
		"bad node addr":  fmt.Sprintf(`{"type":"response","tx":1,"id":%q,"nodes":[{"id":%q,"addr":"nope"}]}`, testIDHex(1), testIDHex(2)),
		"oversized":      strings.Repeat(" ", MaxDatagram+1),
		"too many peers": "",
		"too many nodes": "",
	}
	peers := make([]string, MaxPeersReturned+1)
	for i := range peers {
		peers[i] = fmt.Sprintf(`"127.0.0.1:%d"`, 10000+i)
	}
	cases["too many peers"] = fmt.Sprintf(`{"type":"response","tx":1,"id":%q,"peers":[%s]}`,
		testIDHex(1), strings.Join(peers, ","))
	nodes := make([]string, MaxNodesReturned+1)
	for i := range nodes {
		nodes[i] = fmt.Sprintf(`{"id":%q,"addr":"127.0.0.1:%d"}`, testIDHex(byte(i+2)), 10000+i)
	}
	cases["too many nodes"] = fmt.Sprintf(`{"type":"response","tx":1,"id":%q,"nodes":[%s]}`,
		testIDHex(1), strings.Join(nodes, ","))

	for name, raw := range cases {
		if _, err := DecodeMessage([]byte(raw)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := DecodeMessage([]byte(good)); err != nil {
		t.Fatalf("good ping rejected: %v", err)
	}
}

func TestEncodeRefusesOversized(t *testing.T) {
	m := &Message{Type: MsgResponse, ID: testIDHex(1), Error: strings.Repeat("x", MaxDatagram)}
	if _, err := m.Encode(); err == nil {
		t.Fatal("oversized message encoded")
	}
}

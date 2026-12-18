package main

import (
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func TestNodesIncludeLocalDirectAndRelayed(t *testing.T) {
	self := joinProto(protoUint(1, 5), protoBytes(2, []byte("192.0.2.1/24")), protoBytes(4, []byte("router")), protoBytes(8, []byte("private config secret")), protoBytes(9, []byte("2.6.4")))
	stats := joinProto(protoUint(1, 1234), protoUint(2, 5678), protoUint(5, 675))
	tunnel := joinProto(protoBytes(1, []byte("tcp")), protoBytes(3, protoBytes(1, []byte("tcp://[2001:db8::2]:11010"))))
	conn := joinProto(protoBytes(5, tunnel), protoBytes(6, stats))
	peers, _ := decodeProto(joinProto(protoBytes(2, self), protoBytes(1, joinProto(protoUint(1, 10), protoBytes(2, conn)))))
	route := func(id, addr, cost uint64) []byte {
		ip := joinProto(protoBytes(1, protoUint(1, addr)), protoUint(2, 24))
		return joinProto(protoUint(1, id), protoBytes(2, ip), protoUint(4, cost), protoBytes(6, []byte("<unsafe-host>")), protoBytes(9, []byte("2.7.1")))
	}
	routes, _ := decodeProto(joinProto(protoBytes(1, route(11, 0xc0000203, 2)), protoBytes(1, route(10, 0xc0000202, 1)), protoBytes(1, route(5, 0xc0000201, 0))))
	initialNodes := []string{"tcp://et.nux.l.cd:11010"}
	cloudAddresses := []string{"tcp://et.nux.l.cd:11010", "udp://et.nux.l.cd:11010"}
	nodes := assembleNodes(peers, routes, initialNodes, cloudAddresses)
	if len(nodes) != 3 || nodes[0].Connection != "local" || nodes[0].IPv4 != "192.0.2.1/24" || nodes[0].PeerKey != "5" || nodes[1].PeerKey != "10" {
		t.Fatalf("local node missing or duplicated: %#v", nodes)
	}
	if len(nodes[0].InitialNodes) != 1 || nodes[0].InitialNodes[0] != initialNodes[0] || len(nodes[0].CloudAddresses) != 2 || nodes[0].CloudAddresses[0] != cloudAddresses[0] || nodes[1].InitialNodes != nil || nodes[1].CloudAddresses != nil {
		t.Fatalf("initial nodes must only be attached to the local device: %#v", nodes)
	}
	direct := nodes[1]
	if direct.Connection != "direct" || direct.IPv4 != "192.0.2.2/24" || len(direct.Protocols) != 1 || direct.Protocols[0] != "tcp6" || direct.LatencyMS == nil || *direct.LatencyMS != .675 || direct.RxBytes != "1234" || direct.TxBytes != "5678" {
		t.Fatalf("bad direct node: %#v", direct)
	}
	if nodes[2].Connection != "relay" || nodes[2].LatencyMS != nil || nodes[2].RxBytes != "" {
		t.Fatalf("relay stats fabricated: %#v", nodes[2])
	}
	encoded, err := json.Marshal(nodes)
	if err != nil || strings.Contains(string(encoded), "secret") {
		t.Fatal("node config leaked")
	}
}

func TestNodeAddressesFromConfigExtractsOnlySafeURLs(t *testing.T) {
	configText := []byte(`instance_name = "router"
dhcp = true
listeners = ["tcp://0.0.0.0:11010"]
mapped_listeners = ["tcp://et.nux.l.cd:11010", "udp://et.nux.l.cd:11010"]

[network_identity]
network_name = "test"
network_secret = "must-not-be-returned"

[[peer]]
uri = "tcp://et.nux.l.cd:11010"

`)
	initialNodes, cloudAddresses, ok := nodeAddressesFromConfig(configText)
	if !ok || len(initialNodes) != 1 || initialNodes[0] != "tcp://et.nux.l.cd:11010" || len(cloudAddresses) != 2 || cloudAddresses[0] != "tcp://et.nux.l.cd:11010" {
		t.Fatalf("failed to extract configured peer URLs: %#v, %#v, %v", initialNodes, cloudAddresses, ok)
	}
	encoded, err := json.Marshal(struct {
		InitialNodes []string `json:"initial_nodes"`
	}{initialNodes})
	if err != nil || strings.Contains(string(encoded), "must-not-be-returned") {
		t.Fatalf("configuration secret leaked: %s (%v)", encoded, err)
	}
}

func TestRPCReassemblesOutOfOrderPieces(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	client.SetDeadline(time.Now().Add(time.Second))
	errs := make(chan error, 1)
	go func() {
		var header [4]byte
		if _, err := io.ReadFull(server, header[:]); err != nil {
			errs <- err
			return
		}
		frame := make([]byte, binary.LittleEndian.Uint32(header[:]))
		if _, err := io.ReadFull(server, frame); err != nil {
			errs <- err
			return
		}
		packet, err := decodeProto(frame[16:])
		if err != nil {
			errs <- err
			return
		}
		if packet.nested(4).field(4).value != 3 {
			errs <- io.ErrUnexpectedEOF
			return
		}
		response := protoBytes(1, protoBytes(1, protoUint(1, 42)))
		for _, index := range []int{1, 0} {
			piece := response[:2]
			if index == 1 {
				piece = response[2:]
			}
			payload := joinProto(protoUint(3, 3), protoBytes(5, piece), protoUint(7, 2), protoUint(8, uint64(index)))
			frame := make([]byte, 20)
			binary.LittleEndian.PutUint32(frame, uint32(16+len(payload)))
			frame[12] = 9
			if _, err := server.Write(append(frame, payload...)); err != nil {
				errs <- err
				return
			}
		}
		errs <- nil
	}()
	response, err := readRPC(client, 3)
	if err != nil || response.nested(1).field(1).value != 42 {
		t.Fatalf("multipart response: %v %#v", err, response)
	}
	if err := <-errs; err != nil {
		t.Fatal(err)
	}
}

func TestProtoRejectsTruncationAndOverflow(t *testing.T) {
	for _, input := range [][]byte{{0}, {8, 128}, {10, 255, 255}, {13, 1}, {9, 1}, {15}, {128, 128, 128, 128, 128, 128, 128, 128, 128, 128, 1}} {
		if _, err := decodeProto(input); err == nil {
			t.Fatalf("accepted malformed input %x", input)
		}
	}
}

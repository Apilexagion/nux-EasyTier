package main

// The router's 2.6.4 management portal uses EasyTier's framed protobuf RPC.
// Only ListPeer, ListRoute and ShowNodeInfo are implemented here; no CLI or
// protobuf runtime is needed. Unknown protobuf fields are skipped for wire
// compatibility.
import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/netip"
	"net/url"
	"os"
	"sort"
	"strconv"
	"time"
)

type protoField struct {
	number int
	value  uint64
	data   []byte
}
type protoMessage []protoField

func decodeProto(data []byte) (protoMessage, error) {
	var fields protoMessage
	for len(data) > 0 {
		tag, n := binary.Uvarint(data)
		if n <= 0 || tag>>3 == 0 || tag>>3 > (1<<29)-1 {
			return nil, errors.New("invalid protobuf tag")
		}
		data = data[n:]
		f := protoField{number: int(tag >> 3)}
		switch tag & 7 {
		case 0:
			v, n := binary.Uvarint(data)
			if n <= 0 {
				return nil, errors.New("invalid protobuf integer")
			}
			f.value, data = v, data[n:]
		case 1, 5:
			size := 8
			if tag&7 == 5 {
				size = 4
			}
			if len(data) < size {
				return nil, io.ErrUnexpectedEOF
			}
			if size == 4 {
				f.value = uint64(binary.LittleEndian.Uint32(data))
			} else {
				f.value = binary.LittleEndian.Uint64(data)
			}
			data = data[size:]
		case 2:
			size, n := binary.Uvarint(data)
			if n <= 0 || size > uint64(len(data)-n) {
				return nil, io.ErrUnexpectedEOF
			}
			f.data, data = data[n:n+int(size)], data[n+int(size):]
		default:
			return nil, errors.New("unsupported protobuf wire type")
		}
		fields = append(fields, f)
	}
	return fields, nil
}
func (m protoMessage) field(number int) protoField {
	for _, f := range m {
		if f.number == number {
			return f
		}
	}
	return protoField{}
}
func (m protoMessage) nested(number int) protoMessage {
	fields, _ := decodeProto(m.field(number).data)
	return fields
}
func protoUint(number int, value uint64) []byte {
	b := binary.AppendUvarint(nil, uint64(number<<3))
	return binary.AppendUvarint(b, value)
}
func protoBytes(number int, value []byte) []byte {
	b := binary.AppendUvarint(nil, uint64(number<<3|2))
	b = binary.AppendUvarint(b, uint64(len(value)))
	return append(b, value...)
}
func joinProto(parts ...[]byte) []byte {
	var b []byte
	for _, p := range parts {
		b = append(b, p...)
	}
	return b
}

func readRPC(conn net.Conn, method uint64) (protoMessage, error) {
	// Both descriptor names are PeerManageRpc. Indices are one-based: the
	// installed 2.6.4 service exposes ListPeer=1 and ListRoute=3.
	desc := joinProto(protoBytes(2, []byte("PeerManageRpc")), protoBytes(3, []byte("PeerManageRpc")), protoUint(4, method))
	selector := []byte{0x0a, 0x02, 0x12, 0x00}
	req := joinProto(protoBytes(2, selector), protoUint(3, 2000))
	packet := joinProto(protoUint(1, 1), protoUint(2, 1), protoUint(3, method), protoBytes(4, desc), protoBytes(5, req), protoUint(6, 1), protoUint(7, 1), protoBytes(10, []byte{8, 1, 16, 1}))
	frame := make([]byte, 20)
	binary.LittleEndian.PutUint32(frame, uint32(16+len(packet)))
	binary.LittleEndian.PutUint32(frame[4:], 1)
	binary.LittleEndian.PutUint32(frame[8:], 1)
	frame[12], frame[14] = 8, 1
	binary.LittleEndian.PutUint32(frame[16:], uint32(len(packet)))
	if _, err := io.Copy(conn, bytes.NewReader(append(frame, packet...))); err != nil {
		return nil, err
	}
	var pieces [][]byte
	totalBytes, received := 0, 0
	for {
		header := make([]byte, 4)
		if _, err := io.ReadFull(conn, header); err != nil {
			return nil, err
		}
		size := binary.LittleEndian.Uint32(header)
		if size < 16 || size > 65536 {
			return nil, errors.New("invalid RPC frame size")
		}
		body := make([]byte, size)
		if _, err := io.ReadFull(conn, body); err != nil {
			return nil, err
		}
		if body[8] != 9 {
			return nil, errors.New("unexpected RPC packet")
		}
		m, err := decodeProto(body[16:])
		if err != nil {
			return nil, err
		}
		if m.field(3).value != method || m.field(6).value != 0 {
			return nil, errors.New("unexpected RPC transaction")
		}
		if m.nested(10).field(1).value > 1 {
			return nil, errors.New("unexpected RPC compression")
		}
		total, index := m.field(7).value, m.field(8).value
		if total == 0 {
			total = 1
		}
		if total > 1024 || index >= total {
			return nil, errors.New("invalid RPC pieces")
		}
		if pieces == nil {
			pieces = make([][]byte, total)
		}
		if len(pieces) != int(total) || pieces[index] != nil {
			return nil, errors.New("inconsistent RPC pieces")
		}
		pieces[index] = append([]byte{}, m.field(5).data...)
		received++
		totalBytes += len(pieces[index])
		if totalBytes > 1024*1024 {
			return nil, errors.New("RPC response too large")
		}
		if received == len(pieces) {
			response, err := decodeProto(joinProto(pieces...))
			if err != nil {
				return nil, err
			}
			if len(response.field(2).data) > 0 {
				return nil, errors.New("management RPC returned an error")
			}
			return decodeProto(response.field(1).data)
		}
	}
}

type lanNode struct {
	PeerID         uint64   `json:"peer_id"`
	PeerKey        string   `json:"peer_key"`
	Hostname       string   `json:"hostname"`
	IPv4           string   `json:"ipv4"`
	InitialNodes   []string `json:"initial_nodes"`
	CloudAddresses []string `json:"cloud_addresses"`
	Version        string   `json:"version"`
	Connection     string   `json:"connection"`
	Protocols      []string `json:"protocols"`
	LatencyMS      *float64 `json:"latency_ms"`
	LossRate       *float64 `json:"loss_rate"`
	RxBytes        string   `json:"rx_bytes"`
	TxBytes        string   `json:"tx_bytes"`
	ProxyCIDRs     []string `json:"proxy_cidrs"`
}

func assembleNodes(peers, routes protoMessage, localInitialNodes, localCloudAddresses []string) []lanNode {
	nodes := make([]lanNode, 0)
	self := peers.nested(2)
	if self.field(1).value != 0 {
		nodes = append(nodes, lanNode{
			PeerID: self.field(1).value, PeerKey: strconv.FormatUint(self.field(1).value, 10), Hostname: string(self.field(4).data), IPv4: string(self.field(2).data),
			InitialNodes: localInitialNodes, CloudAddresses: localCloudAddresses, Version: string(self.field(9).data), Connection: "local",
		})
	}
	for _, field := range routes {
		if field.number != 1 {
			continue
		}
		route, err := decodeProto(field.data)
		if err != nil {
			continue
		}
		id := route.field(1).value
		if id == 0 || id == self.field(1).value {
			continue
		}
		n := lanNode{PeerID: id, PeerKey: strconv.FormatUint(id, 10), Hostname: string(route.field(6).data), Version: string(route.field(9).data), Connection: "relay"}
		if route.field(4).value == 0 {
			n.Connection = "local"
		}
		ip := route.nested(2)
		if len(ip) > 0 {
			var octets [4]byte
			binary.BigEndian.PutUint32(octets[:], uint32(ip.nested(1).field(1).value))
			n.IPv4 = fmt.Sprintf("%s/%d", netip.AddrFrom4(octets), ip.field(2).value)
		}
		for _, f := range route {
			if f.number == 5 {
				n.ProxyCIDRs = append(n.ProxyCIDRs, string(f.data))
			}
		}
		var rx, tx uint64
		for _, p := range peers {
			if p.number != 1 {
				continue
			}
			peer, err := decodeProto(p.data)
			if err != nil || peer.field(1).value != id {
				continue
			}
			for _, c := range peer {
				if c.number != 2 {
					continue
				}
				conn, err := decodeProto(c.data)
				if err != nil || conn.field(10).value != 0 {
					continue
				}
				n.Connection = "direct"
				protocol := string(conn.nested(5).field(1).data)
				remote := conn.nested(5).nested(3).field(1).data
				if u, err := url.Parse(string(remote)); err == nil {
					if ip, err := netip.ParseAddr(u.Hostname()); err == nil && ip.Is6() && (protocol == "tcp" || protocol == "udp") {
						protocol += "6"
					}
				}
				found := false
				for _, old := range n.Protocols {
					if old == protocol {
						found = true
					}
				}
				if protocol != "" && !found {
					n.Protocols = append(n.Protocols, protocol)
				}
				stats := conn.nested(6)
				rx += stats.field(1).value
				tx += stats.field(2).value
				latency := float64(stats.field(5).value) / 1000
				if len(stats) > 0 && (n.LatencyMS == nil || latency < *n.LatencyMS) {
					n.LatencyMS = &latency
					loss := float64(math.Float32frombits(uint32(conn.field(7).value)))
					if !math.IsNaN(loss) && !math.IsInf(loss, 0) {
						n.LossRate = &loss
					}
				}
			}
		}
		if n.Connection == "direct" {
			n.RxBytes, n.TxBytes = strconv.FormatUint(rx, 10), strconv.FormatUint(tx, 10)
		}
		nodes = append(nodes, n)
	}
	sort.SliceStable(nodes, func(i, j int) bool {
		if nodes[i].Connection == "local" {
			return true
		}
		if nodes[j].Connection == "local" {
			return false
		}
		a, _ := netip.ParsePrefix(nodes[i].IPv4)
		b, _ := netip.ParsePrefix(nodes[j].IPv4)
		if a.Addr() != b.Addr() {
			return a.Addr().Less(b.Addr())
		}
		return nodes[i].PeerID < nodes[j].PeerID
	})
	return nodes
}

// nodeAddressesFromConfig extracts only the local peer and mapped-listener URLs
// from the local TOML. The network secret is never included in the node response.
func nodeAddressesFromConfig(raw []byte) ([]string, []string, bool) {
	c, err := parse(raw)
	if err != nil {
		return nil, nil, false
	}
	return append([]string{}, c.Peers...), append([]string{}, c.CloudAddresses...), true
}

func queryNodes() ([]lanNode, error) {
	conn, err := net.DialTimeout("tcp", "127.0.0.1:15888", time.Second)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(4 * time.Second))
	peers, err := readRPC(conn, 1)
	if err != nil {
		return nil, err
	}
	routes, err := readRPC(conn, 3)
	if err != nil {
		return nil, err
	}
	self, err := readRPC(conn, 7)
	if err != nil {
		return nil, err
	}
	localInfo := self.nested(1)
	if localInfo.field(1).value == 0 {
		return nil, errors.New("management RPC returned no local node")
	}
	// The compact runtime leaves ListPeer.my_info empty and ListRoute excludes
	// the local node. ShowNodeInfo supplies local identity; address metadata comes
	// from config.toml and is restricted to parsed peer/listener URLs.
	if peers.nested(2).field(1).value == 0 {
		peers = append(peers, protoField{number: 2, data: self.field(1).data})
	}
	configData, err := os.ReadFile(configPath)
	if err != nil {
		return nil, err
	}
	localInitialNodes, localCloudAddresses, ok := nodeAddressesFromConfig(configData)
	if !ok {
		return nil, errors.New("local EasyTier configuration could not be parsed")
	}
	nodes := assembleNodes(peers, routes, localInitialNodes, localCloudAddresses)
	if len(nodes) == 0 {
		return nil, errors.New("management RPC returned no local node")
	}
	return nodes, nil
}

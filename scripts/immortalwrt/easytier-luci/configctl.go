package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	configPath         = "/etc/easytier/config.toml"
	nodeNotesPath      = "/etc/easytier/node-notes.json"
	initScript         = "/etc/init.d/easytier-mini"
	maxBody            = 16 * 1024
	maxNoteRunes       = 128
	maxStoredNotes     = 512
	maxNotesFile       = 128 * 1024
	maxPeers           = 16
	maxListeners       = 8
	maxMappedListeners = 8
)

type config struct {
	InstanceName   string   `json:"instance_name"`
	DHCP           bool     `json:"dhcp"`
	IPv4           string   `json:"ipv4"`
	NetworkName    string   `json:"network_name"`
	Secret         string   `json:"-"`
	HasSecret      bool     `json:"has_secret"`
	Peers          []string `json:"peers"`
	Listeners      []string `json:"listeners"`
	CloudAddresses []string `json:"cloud_addresses"`
	Version        string   `json:"version"`
	Running        bool     `json:"running"`
	Enabled        bool     `json:"enabled"`
	TunIPv4        string   `json:"tun_ipv4"`
}

type update struct {
	Version        string   `json:"version"`
	InstanceName   string   `json:"instance_name"`
	DHCP           bool     `json:"dhcp"`
	IPv4           string   `json:"ipv4"`
	NetworkName    string   `json:"network_name"`
	Secret         string   `json:"network_secret"`
	Peers          []string `json:"peers"`
	Listeners      []string `json:"listeners"`
	CloudAddresses []string `json:"cloud_addresses"`
}

func decodeString(value string) (string, error) {
	var v string
	err := json.Unmarshal([]byte(value), &v)
	return v, err
}

func parse(data []byte) (config, error) {
	var c config
	section, peerIndex := "", -1
	seen := map[string]bool{}
	s := bufio.NewScanner(bytes.NewReader(data))
	for s.Scan() {
		line := strings.TrimSpace(s.Text())
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			switch line {
			case "[network_identity]":
				if section != "" {
					return c, errors.New("unexpected section")
				}
				section = "network_identity"
			case "[[peer]]":
				if section == "" {
					return c, errors.New("missing identity")
				}
				section = "peer"
				c.Peers = append(c.Peers, "")
				peerIndex++
			default:
				return c, errors.New("unsupported configuration section")
			}
			continue
		}
		pair := strings.SplitN(line, "=", 2)
		if len(pair) != 2 {
			return c, errors.New("invalid configuration line")
		}
		key, value := strings.TrimSpace(pair[0]), strings.TrimSpace(pair[1])
		id := section + "." + key
		if section == "peer" {
			id += strconv.Itoa(peerIndex)
		}
		if seen[id] {
			return c, errors.New("duplicate configuration key")
		}
		seen[id] = true
		switch section + "." + key {
		case ".instance_name":
			c.InstanceName, _ = decodeString(value)
			if c.InstanceName == "" {
				return c, errors.New("invalid instance name")
			}
		case ".dhcp":
			if value != "true" && value != "false" {
				return c, errors.New("invalid DHCP value")
			}
			c.DHCP = value == "true"
		case ".ipv4":
			var err error
			c.IPv4, err = decodeString(value)
			if err != nil {
				return c, err
			}
		case ".listeners":
			if err := json.Unmarshal([]byte(value), &c.Listeners); err != nil || c.Listeners == nil {
				return c, errors.New("invalid listener list")
			}
		case ".mapped_listeners":
			if err := json.Unmarshal([]byte(value), &c.CloudAddresses); err != nil || c.CloudAddresses == nil {
				return c, errors.New("invalid mapped listener list")
			}
		case "network_identity.network_name":
			c.NetworkName, _ = decodeString(value)
		case "network_identity.network_secret":
			c.Secret, _ = decodeString(value)
		case "peer.uri":
			uri, err := decodeString(value)
			if err != nil || peerIndex < 0 {
				return c, errors.New("invalid peer URI")
			}
			c.Peers[peerIndex] = uri
		default:
			return c, errors.New("unsupported configuration key")
		}
	}
	if err := s.Err(); err != nil {
		return c, err
	}
	if !seen[".listeners"] || !seen[".dhcp"] || c.InstanceName == "" || c.NetworkName == "" || c.Secret == "" || len(c.Peers) > maxPeers {
		return c, errors.New("incomplete configuration")
	}
	for _, peer := range c.Peers {
		if !validPeer(peer) {
			return c, errors.New("invalid peer URI")
		}
	}
	if len(c.CloudAddresses) > maxMappedListeners {
		return c, errors.New("too many mapped listener URIs")
	}
	for _, address := range c.CloudAddresses {
		if !validPeer(address) {
			return c, errors.New("invalid mapped listener URI")
		}
	}
	if _, err := validate(update{InstanceName: c.InstanceName, NetworkName: c.NetworkName, Peers: c.Peers, Listeners: c.Listeners, IPv4: c.IPv4, DHCP: c.DHCP}, c); err != nil {
		return c, err
	}
	return c, nil
}

func validPeer(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "tcp" && u.Scheme != "udp") || u.User != nil || u.Hostname() == "" || u.Host != strings.TrimPrefix(raw, u.Scheme+"://") || strings.ContainsAny(raw, "$%\\") {
		return false
	}
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil || port == 0 {
		return false
	}
	if _, err := netip.ParseAddr(u.Hostname()); err == nil {
		return true
	}
	if len(u.Hostname()) > 253 || strings.Contains(u.Host, "[") {
		return false
	}
	for _, label := range strings.Split(u.Hostname(), ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	return true
}

func validate(req update, old config) (config, error) {
	req.InstanceName = strings.TrimSpace(req.InstanceName)
	req.NetworkName = strings.TrimSpace(req.NetworkName)
	req.IPv4 = strings.TrimSpace(req.IPv4)
	if len(req.InstanceName) < 1 || len(req.InstanceName) > 64 || strings.ContainsAny(req.InstanceName, "\r\n\x00") {
		return config{}, errors.New("invalid instance name")
	}
	if len(req.NetworkName) < 1 || len(req.NetworkName) > 128 || strings.ContainsAny(req.NetworkName, "\r\n\x00") {
		return config{}, errors.New("invalid network name")
	}
	secret := req.Secret
	if secret == "" {
		secret = old.Secret
	}
	for _, v := range []string{req.InstanceName, req.NetworkName, secret} {
		if strings.IndexFunc(v, unicode.IsControl) >= 0 || strings.Contains(v, "${") {
			return config{}, errors.New("unsupported character")
		}
	}
	if len(secret) == 0 || len(secret) > 512 || strings.ContainsAny(secret, "\r\n\x00") {
		return config{}, errors.New("invalid network secret")
	}
	if req.IPv4 != "" {
		prefix, err := netip.ParsePrefix(req.IPv4)
		if err != nil || !prefix.Addr().Is4() || !prefix.Addr().IsGlobalUnicast() || prefix.Bits() == 0 || req.DHCP {
			return config{}, errors.New("invalid IPv4 prefix or conflicting DHCP setting")
		}
	}
	if !req.DHCP && req.IPv4 == "" {
		return config{}, errors.New("static IPv4 is required when DHCP is disabled")
	}
	if req.Listeners == nil {
		req.Listeners = old.Listeners
	}
	if req.CloudAddresses == nil {
		req.CloudAddresses = old.CloudAddresses
	}
	if len(req.Listeners) > maxListeners || len(req.Peers) > maxPeers || len(req.CloudAddresses) > maxMappedListeners || len(req.Listeners)+len(req.Peers) == 0 {
		return config{}, errors.New("provide a listener or peer URI within the supported limits")
	}
	listeners := make([]string, 0, len(req.Listeners))
	for _, listener := range req.Listeners {
		listener = strings.TrimSpace(listener)
		u, err := url.Parse(listener)
		if err != nil || !validPeer(listener) {
			return config{}, errors.New("invalid listener URI")
		}
		if addr, err := netip.ParseAddr(u.Hostname()); err != nil || addr.IsMulticast() {
			return config{}, errors.New("listener must bind an IP address")
		}
		if slices.Contains(listeners, listener) {
			return config{}, errors.New("duplicate listener URI")
		}
		listeners = append(listeners, listener)
	}
	peers := make([]string, 0, len(req.Peers))
	for _, peer := range req.Peers {
		peer = strings.TrimSpace(peer)
		if len(peer) > 512 || !validPeer(peer) {
			return config{}, errors.New("invalid peer URI")
		}
		peers = append(peers, peer)
	}
	cloudAddresses := make([]string, 0, len(req.CloudAddresses))
	for _, address := range req.CloudAddresses {
		address = strings.TrimSpace(address)
		if len(address) > 512 || !validPeer(address) {
			return config{}, errors.New("invalid mapped listener URI")
		}
		if slices.Contains(cloudAddresses, address) {
			return config{}, errors.New("duplicate mapped listener URI")
		}
		cloudAddresses = append(cloudAddresses, address)
	}
	return config{InstanceName: req.InstanceName, DHCP: req.DHCP, IPv4: req.IPv4, NetworkName: req.NetworkName, Secret: secret, Peers: peers, Listeners: listeners, CloudAddresses: cloudAddresses}, nil
}

func quote(s string) string { b, _ := json.Marshal(s); return string(b) }
func render(c config) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "instance_name = %s\ndhcp = %t\nlisteners = [", quote(c.InstanceName), c.DHCP)
	for i, listener := range c.Listeners {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(quote(listener))
	}
	b.WriteString("]\n")
	if len(c.CloudAddresses) > 0 {
		b.WriteString("mapped_listeners = [")
		for i, address := range c.CloudAddresses {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(quote(address))
		}
		b.WriteString("]\n")
	}
	if c.IPv4 != "" {
		fmt.Fprintf(&b, "ipv4 = %s\n", quote(c.IPv4))
	}
	fmt.Fprintf(&b, "\n[network_identity]\nnetwork_name = %s\nnetwork_secret = %s\n", quote(c.NetworkName), quote(c.Secret))
	for _, peer := range c.Peers {
		fmt.Fprintf(&b, "\n[[peer]]\nuri = %s\n", quote(peer))
	}
	return []byte(b.String())
}

func digest(data []byte) string { sum := sha256.Sum256(data); return hex.EncodeToString(sum[:]) }

func saveAtomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".easytier-config-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

type nodeNoteUpdate struct {
	PeerID string `json:"peer_id"`
	Note   string `json:"note"`
}

func validPeerIDKey(value string) bool {
	id, err := strconv.ParseUint(value, 10, 64)
	return err == nil && id != 0 && strconv.FormatUint(id, 10) == value
}

func validateNodeNote(value string) bool {
	return utf8.RuneCountInString(value) <= maxNoteRunes && strings.IndexFunc(value, unicode.IsControl) < 0
}

func readNodeNotes(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return map[string]string{}, nil
	}
	if err != nil || len(data) > maxNotesFile {
		return nil, errors.New("cannot read node notes")
	}
	var notes map[string]string
	if json.Unmarshal(data, &notes) != nil || len(notes) > maxStoredNotes {
		return nil, errors.New("invalid node notes file")
	}
	if notes == nil {
		notes = map[string]string{}
	}
	for id, note := range notes {
		if !validPeerIDKey(id) || !validateNodeNote(note) || note == "" {
			return nil, errors.New("invalid node note entry")
		}
	}
	return notes, nil
}

func saveNodeNote(path string, input []byte) int {
	if len(input) == 0 || len(input) > maxBody {
		return 10
	}
	var req nodeNoteUpdate
	if json.Unmarshal(input, &req) != nil || !validPeerIDKey(req.PeerID) || !validateNodeNote(req.Note) {
		return 10
	}
	lock, err := os.Open(filepath.Dir(path))
	if err != nil {
		return 12
	}
	defer lock.Close()
	if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return 11
	}
	notes, err := readNodeNotes(path)
	if err != nil {
		return 16
	}
	if req.Note == "" {
		if _, exists := notes[req.PeerID]; !exists {
			return 13
		}
		delete(notes, req.PeerID)
	} else {
		if old, exists := notes[req.PeerID]; exists && old == req.Note {
			return 13
		}
		if _, exists := notes[req.PeerID]; !exists && len(notes) >= maxStoredNotes {
			return 10
		}
		notes[req.PeerID] = req.Note
	}
	data, err := json.MarshalIndent(notes, "", "  ")
	if err != nil || len(data)+1 > maxNotesFile {
		return 12
	}
	data = append(data, '\n')
	if saveAtomic(path, data) != nil {
		return 12
	}
	return 0
}

func publicState(path string) (config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return config{}, err
	}
	c, err := parse(data)
	if err != nil {
		return config{}, err
	}
	c.Version, c.HasSecret = digest(data), true
	c.Secret = ""
	c.Running = exec.Command(initScript, "running").Run() == nil
	c.Enabled = exec.Command(initScript, "enabled").Run() == nil
	if out, err := exec.Command("/sbin/ip", "-4", "-o", "addr", "show", "dev", "tun0").Output(); err == nil {
		fields := strings.Fields(string(out))
		for i, field := range fields {
			if field == "inet" && i+1 < len(fields) {
				c.TunIPv4 = fields[i+1]
				break
			}
		}
	}
	return c, nil
}

func apply(path string, input []byte, restart func() bool) int {
	if len(input) == 0 || len(input) > maxBody {
		return 10
	}
	lock, err := os.Open(filepath.Dir(path))
	if err != nil {
		return 12
	}
	defer lock.Close()
	if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return 11
	}
	var req update
	if json.Unmarshal(input, &req) != nil {
		return 10
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return 12
	}
	if req.Version != digest(data) {
		return 11
	}
	old, err := parse(data)
	if err != nil {
		return 16
	}
	newConfig, err := validate(req, old)
	if err != nil {
		return 10
	}
	updated := render(newConfig)
	if _, err := parse(updated); err != nil {
		return 10
	}
	if old.InstanceName == newConfig.InstanceName && old.NetworkName == newConfig.NetworkName && old.Secret == newConfig.Secret && old.IPv4 == newConfig.IPv4 && old.DHCP == newConfig.DHCP && slices.Equal(old.Peers, newConfig.Peers) && slices.Equal(old.Listeners, newConfig.Listeners) && slices.Equal(old.CloudAddresses, newConfig.CloudAddresses) {
		return 13
	}
	if saveAtomic(path+".bak", data) != nil || saveAtomic(path, updated) != nil {
		return 12
	}
	if restart() {
		return 0
	}
	if saveAtomic(path, data) != nil || !restart() {
		return 15
	}
	return 14
}

func main() {
	if len(os.Args) != 2 {
		os.Exit(10)
	}
	switch os.Args[1] {
	case "nodes":
		nodes, err := queryNodes()
		if err != nil {
			os.Exit(17)
		}
		if json.NewEncoder(os.Stdout).Encode(struct {
			Nodes []lanNode `json:"nodes"`
		}{nodes}) != nil {
			os.Exit(12)
		}
	case "notes":
		notes, err := readNodeNotes(nodeNotesPath)
		if err != nil || json.NewEncoder(os.Stdout).Encode(struct {
			Notes map[string]string `json:"notes"`
		}{notes}) != nil {
			os.Exit(12)
		}
	case "note":
		input, err := io.ReadAll(io.LimitReader(os.Stdin, maxBody+1))
		if err != nil {
			os.Exit(10)
		}
		os.Exit(saveNodeNote(nodeNotesPath, input))
	case "read":
		c, err := publicState(configPath)
		if err != nil {
			os.Exit(16)
		}
		if json.NewEncoder(os.Stdout).Encode(c) != nil {
			os.Exit(12)
		}
	case "apply":
		input, err := io.ReadAll(io.LimitReader(os.Stdin, maxBody+1))
		if err != nil {
			os.Exit(10)
		}
		os.Exit(apply(configPath, input, restartService))
	default:
		os.Exit(10)
	}
}

func restartService() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if exec.CommandContext(ctx, initScript, "restart").Run() != nil {
		return false
	}
	time.Sleep(1200 * time.Millisecond)
	return exec.CommandContext(ctx, initScript, "running").Run() == nil
}

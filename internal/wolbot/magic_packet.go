package wolbot

import (
	"fmt"
	"net"
	"strings"

	"github.com/oekit/pkg/errors"
)

// NormalizeMAC converts hyphen/dot/colon/raw MAC representations to lowercase
// colon format ("aa:bb:cc:dd:ee:ff"), returning "" when invalid.
func NormalizeMAC(raw string) string {
	var hex strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F') {
			hex.WriteRune(r)
		}
	}
	s := strings.ToLower(hex.String())
	if len(s) != 12 {
		return ""
	}
	parts := make([]string, 6)
	for i := 0; i < 6; i++ {
		parts[i] = s[i*2 : i*2+2]
	}
	return strings.Join(parts, ":")
}

// BuildMagicPacket constructs a standard 102-byte Wake-on-LAN Magic Packet:
// 6 bytes of 0xFF followed by 16 repetitions of the target 6-byte MAC address.
func BuildMagicPacket(mac string) ([]byte, error) {
	norm := NormalizeMAC(mac)
	if norm == "" {
		return nil, errors.New(fmt.Sprintf("invalid MAC address: %q", mac))
	}
	hw, err := net.ParseMAC(norm)
	if err != nil || len(hw) != 6 {
		return nil, errors.Wrap(err, "parse mac")
	}
	pkt := make([]byte, 102)
	for i := 0; i < 6; i++ {
		pkt[i] = 0xFF
	}
	for i := 6; i < 102; i += 6 {
		copy(pkt[i:i+6], hw)
	}
	return pkt, nil
}

// SendUDPMagicPacket broadcasts a Wake-on-LAN Magic Packet via UDP IPv4.
func SendUDPMagicPacket(mac, broadcastIP string, port int) error {
	pkt, err := BuildMagicPacket(mac)
	if err != nil {
		return err
	}
	ip := strings.TrimSpace(broadcastIP)
	if ip == "" {
		ip = "255.255.255.255"
	}
	if port <= 0 {
		port = 9
	}
	remote, err := net.ResolveUDPAddr("udp4", net.JoinHostPort(ip, fmt.Sprintf("%d", port)))
	if err != nil {
		return errors.Wrap(err, "resolve udp broadcast addr")
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		return errors.Wrap(err, "listen udp socket")
	}
	defer func() { _ = conn.Close() }()
	if err := conn.SetWriteBuffer(len(pkt) * 2); err != nil {
		return errors.Wrap(err, "set udp write buffer")
	}
	if _, err := conn.WriteToUDP(pkt, remote); err != nil {
		return errors.Wrap(err, "write magic packet")
	}
	return nil
}

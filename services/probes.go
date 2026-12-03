package services

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"time"

	"github.com/id0ubl3g/tracker-bit-gin-api/models"
	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
)

const (
	pingCount       = 3
	pingWait        = 1500 * time.Millisecond
	pingSpacing     = 200 * time.Millisecond
	icmpProtocolV4  = 1
	pingPayloadText = "TrackerBit"
)

// ErrPingUnavailable means the server running the API cannot send ICMP, which
// says nothing about the target, so the check is not counted as a failure.
var ErrPingUnavailable = errors.New("ping indisponível neste servidor (ICMP bloqueado)")

// checkPing sends pingCount ICMP echo requests, without privileges (a datagram
// ICMP socket, allowed by net.ipv4.ping_group_range, the default in Docker).
// The response time is the median round trip. No answer at all is offline, and
// a lost packet makes the check degraded.
func (c *Checker) checkPing(ctx context.Context, host string, slowAfter time.Duration) CheckResult {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()

	start := time.Now()
	ips, err := c.resolver.LookupIP(ctx, "ip4", host)
	if err != nil || len(ips) == 0 {
		if err == nil {
			err = errors.New("sem endereço IPv4")
		}
		result := offline(time.Since(start), describeError(err))
		result.hostNotFound = isHostNotFound(err)
		return result
	}
	target := &net.UDPAddr{IP: ips[0]}

	conn, err := icmp.ListenPacket("udp4", "0.0.0.0")
	if err != nil {
		return CheckResult{Status: models.MonitorStatusUnknown, Error: ErrPingUnavailable.Error(), CheckedAt: now()}
	}
	defer conn.Close()

	var rtts []time.Duration
	for seq := 1; seq <= pingCount; seq++ {
		if seq > 1 {
			select {
			case <-ctx.Done():
			case <-time.After(pingSpacing):
			}
		}
		if ctx.Err() != nil {
			break
		}
		if rtt, ok := echo(ctx, conn, target, seq); ok {
			rtts = append(rtts, rtt)
		}
	}

	if len(rtts) == 0 {
		return offline(time.Since(start), "Sem resposta ao ping")
	}
	slices.Sort(rtts)
	rtt := rtts[len(rtts)/2].Milliseconds()
	result := CheckResult{
		Status:       models.MonitorStatusOnline,
		ResponseTime: rtt,
		Measures:     &models.Measures{Latency: rtt},
		CheckedAt:    now(),
	}
	switch {
	case len(rtts) < pingCount:
		result.Status = models.MonitorStatusDegraded
		result.Error = fmt.Sprintf("Perda de pacotes (%d de %d sem resposta)", pingCount-len(rtts), pingCount)
	case time.Duration(rtt)*time.Millisecond > slowAfter:
		result.Status = models.MonitorStatusDegraded
		result.Error = fmt.Sprintf("Resposta lenta (acima de %d ms)", slowAfter.Milliseconds())
		result.Slow = true
	}
	return result
}

func echo(ctx context.Context, conn *icmp.PacketConn, target net.Addr, seq int) (time.Duration, bool) {
	message := icmp.Message{
		Type: ipv4.ICMPTypeEcho,
		Body: &icmp.Echo{ID: os.Getpid() & 0xffff, Seq: seq, Data: []byte(pingPayloadText)},
	}
	packet, err := message.Marshal(nil)
	if err != nil {
		return 0, false
	}
	deadline := time.Now().Add(pingWait)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetReadDeadline(deadline)

	sent := time.Now()
	if _, err := conn.WriteTo(packet, target); err != nil {
		return 0, false
	}
	buffer := make([]byte, 1500)
	for {
		n, from, err := conn.ReadFrom(buffer)
		if err != nil {
			return 0, false
		}
		reply, err := icmp.ParseMessage(icmpProtocolV4, buffer[:n])
		if err != nil || reply.Type != ipv4.ICMPTypeEchoReply {
			continue
		}
		// The kernel picks the ID of a datagram ICMP socket and only delivers
		// its own replies, so the sequence and the sender identify the answer.
		body, ok := reply.Body.(*icmp.Echo)
		fromIP, _ := from.(*net.UDPAddr)
		if ok && body.Seq == seq && fromIP != nil && fromIP.IP.Equal(target.(*net.UDPAddr).IP) {
			return time.Since(sent), true
		}
	}
}

// checkPort opens a TCP connection to host:port. The response time is the time
// to connect, the network latency to that service.
func (c *Checker) checkPort(ctx context.Context, address string, slowAfter time.Duration) CheckResult {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()

	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return offline(0, "Endereço inválido, use host:porta")
	}
	start := time.Now()
	ips, err := c.resolver.LookupHost(ctx, host)
	if err != nil || len(ips) == 0 {
		if err == nil {
			err = errors.New("sem endereço")
		}
		result := offline(time.Since(start), describeError(err))
		result.hostNotFound = isHostNotFound(err)
		return result
	}

	dialStart := time.Now()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(ips[0], port))
	latency := time.Since(dialStart)
	if err != nil {
		result := offline(latency, describeError(err))
		result.localFailure = isLocalFailure(err)
		return result
	}
	_ = conn.Close()

	ms := latency.Milliseconds()
	result := CheckResult{
		Status:       models.MonitorStatusOnline,
		ResponseTime: ms,
		Measures:     &models.Measures{Latency: ms},
		CheckedAt:    now(),
	}
	if latency > slowAfter {
		result.Status = models.MonitorStatusDegraded
		result.Error = fmt.Sprintf("Resposta lenta (acima de %d ms)", slowAfter.Milliseconds())
		result.Slow = true
	}
	return result
}

func now() time.Time {
	return time.Now().UTC().Truncate(time.Millisecond)
}

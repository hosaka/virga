package fake

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync/atomic"
	"testing"
)

// The parts of a DNS message the answers are made of.
const (
	dnsHeader  = 12 // the length of the header, after which the question starts
	dnsTypeA   = 1
	dnsClassIN = 1
)

// Names makes every host name resolve to addresses, IPv4 ones and 127.0.0.1 without any, for the test, until forget is called, after which none resolves.
func Names(t testing.TB, addresses ...string) (forget func()) {
	t.Helper()

	if len(addresses) == 0 {
		addresses = []string{"127.0.0.1"}
	}

	var forgotten atomic.Bool

	saved := net.DefaultResolver
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		if forgotten.Load() {
			return nil, errors.New("the name server is gone")
		}

		client, server := net.Pipe()
		go answerLookup(server, addresses)

		return client, nil
	}}

	t.Cleanup(func() { net.DefaultResolver = saved })

	return func() { forgotten.Store(true) }
}

// answerLookup answers the one question conn carries, each message after its length as over TCP: a record for each of addresses to an A question, and none to any other.
func answerLookup(conn net.Conn, addresses []string) {
	defer func() { _ = conn.Close() }()

	var length uint16

	err := binary.Read(conn, binary.BigEndian, &length)
	if err != nil {
		return
	}

	query := make([]byte, length)

	_, err = io.ReadFull(conn, query)
	if err != nil {
		return
	}

	end := dnsHeader
	for query[end] != 0 {
		end += int(query[end]) + 1
	}

	question := query[dnsHeader : end+5] // the name's last byte, then its type and class
	isA := binary.BigEndian.Uint16(query[end+1:]) == dnsTypeA

	answer := append([]byte{}, query[:2]...)                    // the query's id
	answer = append(answer, 0x81, 0x80, 0, 1, 0, 0, 0, 0, 0, 0) // an answer without an error, to one question
	answer = append(answer, question...)

	if isA {
		answer[7] = byte(len(addresses))

		for _, address := range addresses {
			answer = append(answer, 0xc0, dnsHeader, 0, dnsTypeA, 0, dnsClassIN, 0, 0, 0, 0, 0, 4) // of the question's name, for no time at all
			answer = append(answer, net.ParseIP(address).To4()...)
		}
	}

	_, _ = conn.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(answer))), answer...))
}

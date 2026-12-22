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

// Names makes every host name resolve to 127.0.0.1 for the test, until forget is called, after which none resolves.
func Names(t testing.TB) (forget func()) {
	t.Helper()

	var forgotten atomic.Bool

	saved := net.DefaultResolver
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		if forgotten.Load() {
			return nil, errors.New("the name server is gone")
		}

		client, server := net.Pipe()
		go answerLookup(server)

		return client, nil
	}}

	t.Cleanup(func() { net.DefaultResolver = saved })

	return func() { forgotten.Store(true) }
}

// answerLookup answers the one question conn carries, each message after its length as over TCP: 127.0.0.1 for an A record, and no record of any other type.
func answerLookup(conn net.Conn) {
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
		answer[7] = 1                                                                          // one record
		answer = append(answer, 0xc0, dnsHeader, 0, dnsTypeA, 0, dnsClassIN, 0, 0, 0, 0, 0, 4) // of the question's name, for no time at all
		answer = append(answer, 127, 0, 0, 1)
	}

	_, _ = conn.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(answer))), answer...))
}

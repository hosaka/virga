package model_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/topology"
)

type fakePart struct {
	N int
}

func decodeFake(data []byte) (any, error) {
	p := &fakePart{}

	err := json.Unmarshal(data, p)
	if err != nil {
		return nil, err
	}

	return p, nil
}

func TestDocumentRoundTrips(t *testing.T) {
	c := model.New()
	c.Topology = topology.Reference()
	c.Nodes["node-1"] = model.Node{Address: "10.171.0.11:8443"}
	c.Server = &model.Server{Version: "7.8", Config: map[string]string{"cluster.https_address": "x"}, Address: "10.171.0.11:8443", Fingerprint: "1a2b"}
	c.Members["node-1"] = model.Member{Status: model.Online, Roles: []string{"database-leader"}}
	c.SetPart("fake", &fakePart{N: 3})

	data, err := json.Marshal(c)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}

	doc := map[string]json.RawMessage{}

	err = json.Unmarshal(data, &doc)
	if err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}

	keys := slices.Sorted(maps.Keys(doc))
	if !slices.Equal(keys, []string{"core", "fake"}) || !bytes.HasPrefix(data, []byte(`{"core":`)) {
		t.Fatalf("the document's keys are %v, want core first, then fake:\n%s", keys, data)
	}

	got, err := model.Decode(data, model.Codec{"fake": decodeFake})
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}

	again, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}

	if !bytes.Equal(again, data) {
		t.Fatalf("the decoded model marshals differently:\n%s\nwant:\n%s", again, data)
	}

	p, ok := got.Part("fake").(*fakePart)
	if !ok || p.N != 3 {
		t.Fatalf("Part(fake) = %#v, want &fakePart{N: 3}", got.Part("fake"))
	}

	if !slices.Equal(got.Modules(), []string{"fake"}) {
		t.Fatalf("Modules() = %v, want [fake]", got.Modules())
	}
}

func TestDecodePassesOverAPartWithoutADecoder(t *testing.T) {
	saved := []byte(`{"core":{"nodes":{},"members":{}},"fake":{"N":3},"plain":{}}`)

	c, err := model.Decode(saved, model.Codec{"fake": decodeFake, "plain": nil})
	if err != nil || c.HasPart("plain") || !c.HasPart("fake") {
		t.Fatalf("Decode() = %+v, %v, want fake's part and none of plain", c, err)
	}

	_, err = model.Decode(saved, model.Codec{"fake": decodeFake})
	if err == nil || !strings.Contains(err.Error(), "a part of module plain, which isn't loaded here") {
		t.Fatalf("Decode() with a codec that lacks plain = %v, want an error that plain isn't loaded", err)
	}
}

func TestEmptyModel(t *testing.T) {
	data, err := json.Marshal(model.New())
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}

	s := string(data)
	if !strings.Contains(s, `"nodes":{}`) || !strings.Contains(s, `"members":{}`) || strings.Contains(s, `"server"`) || strings.Contains(s, `"topology"`) || strings.Contains(s, `"members_unread"`) {
		t.Fatalf("the empty model is %s, want empty nodes and members and neither server, topology nor members_unread", s)
	}
}

func TestMemberNames(t *testing.T) {
	read := model.New()
	read.Server = &model.Server{Version: "7.8"}
	read.Members["node-2"], read.Members["node-1"] = model.Member{}, model.Member{}

	names, err := read.MemberNames()
	if err != nil || !slices.Equal(names, []string{"node-1", "node-2"}) {
		t.Errorf("MemberNames() of a cluster of two = %q, %v, want both in order", names, err)
	}

	names, err = model.New().MemberNames()
	if len(names) != 0 || !errors.Is(err, model.ErrNoCluster) {
		t.Errorf("MemberNames() without a cluster = %q, %v, want ErrNoCluster", names, err)
	}

	unread := model.New()
	unread.MembersUnread = "RAFT cluster is unavailable"

	empty := model.New()
	empty.Server = &model.Server{Version: "7.8"}

	for want, c := range map[string]*model.Cluster{"RAFT cluster is unavailable": unread, "the list is empty": empty} {
		names, err = c.MemberNames()
		if err == nil || len(names) != 0 || errors.Is(err, model.ErrNoCluster) || !errors.Is(err, model.ErrMembersUnread) || !strings.HasSuffix(err.Error(), ": "+want) {
			t.Errorf("MemberNames() of a cluster whose list wasn't read = %q, %v, want ErrMembersUnread with %q and not ErrNoCluster", names, err, want)
		}
	}
}

func TestDecodeRefuses(t *testing.T) {
	codec := model.Codec{"fake": decodeFake}

	_, err := model.Decode([]byte(`{"core":{"nodes":{},"members":{}},"linstor":{}}`), codec)
	if err == nil || !strings.Contains(err.Error(), "linstor") {
		t.Fatalf("Decode() = %v, want an error naming linstor", err)
	}

	_, err = model.Decode([]byte(`{"core":{"nodes":{},"members":{},"colour":"red"}}`), codec)
	if err == nil || !strings.Contains(err.Error(), "core") || !strings.Contains(err.Error(), "colour") {
		t.Fatalf("Decode() of a core with a field the binary doesn't know = %v, want an error naming the core and the field", err)
	}

	for _, data := range []string{`{"core":{"nodes":{`, `null`, `[]`, `{"fake":{"N":3}}`} {
		_, err := model.Decode([]byte(data), codec)
		if err == nil {
			t.Fatalf("Decode(%s) succeeded, want an error", data)
		}
	}
}

func TestHasPart(t *testing.T) {
	c := model.New()
	if c.HasPart("m") {
		t.Fatalf("HasPart(m) = true before SetPart, want false")
	}

	c.SetPart("m", nil)

	if !c.HasPart("m") {
		t.Fatalf("HasPart(m) = false after SetPart, want true")
	}
}

func TestPartPanicsWhenAbsent(t *testing.T) {
	defer func() {
		r := recover()
		if !strings.Contains(fmt.Sprint(r), "linstor") {
			t.Fatalf("recover() = %v, want a message naming linstor", r)
		}
	}()

	model.New().Part("linstor")
}

func TestWontRecover(t *testing.T) {
	e := errors.New("node-2 was deleted")

	err := model.WontRecover(e)
	if !errors.Is(err, model.ErrWontRecover) || !strings.Contains(err.Error(), e.Error()) {
		t.Fatalf("WontRecover(e) = %v, want an error that is ErrWontRecover and keeps e's text", err)
	}
}

func TestSecret(t *testing.T) {
	secret := []string{
		"acme.eab.hmac", "acme.provider.environment", "core.proxy_http", "core.proxy_https",
		"instances.tpm.platform_key", "loki.auth.password", "authorization.openfga.api.token", "network.ovn.client_key",
		"storage.linstor.client_key", "logging.syslog01.target.password",
		"oidc.client.secret", "core.trust_password", "acme.api_token", "user.api-key",
	}

	for _, key := range secret {
		if !model.Secret(key) {
			t.Errorf("Secret(%s) = false, want true", key)
		}
	}

	plain := []string{
		"core.https_address", "storage.linstor.controller_connection", "network.ovn.northbound_connection",
		"network.ovn.ca_cert", "user.keyboard", "cluster.join_token_expiry", "core.remote_token_expiry",
	}

	for _, key := range plain {
		if model.Secret(key) {
			t.Errorf("Secret(%s) = true, want false", key)
		}
	}
}

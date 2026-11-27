package warp

import (
	"context"
	"crypto/ecdh"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRegistrationSendsOnlyPublicKeyAndCanBeActivatedSeparately(t *testing.T) {
	const peer = "AgICAgICAgICAgICAgICAgICAgICAgICAgICAgICAgI="
	var public string
	var calls []string
	client := NewClient()
	client.http.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		calls = append(calls, req.Method)
		var response string
		switch req.Method {
		case http.MethodPost:
			var body map[string]string
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			public = body["key"]
			response = `{"result":{"id":"synthetic-id","token":"synthetic-token"}}`
		case http.MethodPatch:
			if req.URL.Path != "/v0i1909051800/reg/synthetic-id" || req.Header.Get("Authorization") != "Bearer synthetic-token" {
				t.Fatal("wrong activation target")
			}
			response = `{"result":{"config":{"peers":[{"public_key":"` + peer + `"}],"interface":{"addresses":{"v4":"192.0.2.2","v6":"2001:db8::2"}}}}}`
		default:
			t.Fatal("unexpected request")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(response))}, nil
	})
	registration, err := client.Register(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	private, err := base64.StdEncoding.DecodeString(registration.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ecdh.X25519().NewPrivateKey(private)
	if err != nil || public != base64.StdEncoding.EncodeToString(key.PublicKey().Bytes()) || public == registration.PrivateKey {
		t.Fatal("registration request did not use the generated public key")
	}
	credentials, err := client.Enable(context.Background(), registration)
	if err != nil || credentials.PeerKey != peer || len(credentials.Addresses) != 2 {
		t.Fatalf("invalid activation result: %v", err)
	}
	if strings.Join(calls, ",") != "POST,PATCH" {
		t.Fatal("unexpected registration request sequence")
	}
}

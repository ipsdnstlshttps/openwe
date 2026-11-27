package profile

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
)

const fixtureVLESS = "00000000-0000-4000-8000-000000000001"

func TestImportVLESSURI(t *testing.T) {
	key := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	encrypted := "mlkem768x25519plus.native.0rtt." + key
	executable := os.Getenv("OPENWE_TEST_XRAY")
	for _, tc := range []struct {
		name  string
		query string
	}{
		{"raw TLS", "type=tcp&security=tls"},
		{"raw TLS Vision", "type=tcp&security=tls&flow=xtls-rprx-vision"},
		{"REALITY", "type=tcp&security=reality&fp=firefox&sni=front.example&sid=1122&pbk=" + key},
		{"REALITY Vision", "type=tcp&security=reality&fp=firefox&sni=front.example&sid=1122&pbk=" + key + "&flow=xtls-rprx-vision"},
		{"WS TLS", "type=ws&security=tls&sni=front.example&host=ws.example&path=%2Ftest"},
		{"gRPC TLS", "type=grpc&security=tls&serviceName=test%2Fservice"},
		{"VLESS Encryption", "type=tcp&security=tls&encryption=" + url.QueryEscape(encrypted)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nodes, err := ImportVLESS("vless://" + fixtureVLESS + "@[2001:db8::1]:443?" + tc.query + "#Demo%20profile")
			if err != nil || len(nodes) != 1 {
				t.Fatalf("import failed: %v", err)
			}
			entry := nodes[0].Entry
			v := entry.Profile.VLESS
			if entry.Name != "Demo profile" || v.Address != "2001:db8::1" ||
				strings.Contains(tc.query, "encryption=") && v.Encryption != encrypted {
				t.Fatal("node parameters changed during import")
			}
			if executable == "" {
				return
			}
			config, err := json.Marshal(map[string]any{"outbounds": []any{v.Outbound("test", v.Address)}})
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(executable, "run", "-test", "-c", "stdin:")
			cmd.Stdin = strings.NewReader(string(config))
			if _, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("supplied Xray rejected generated config: %v", err)
			}
		})
	}
}

func TestImportXraySeparatesPolicyAndNodes(t *testing.T) {
	out := `{"protocol":"vless","tag":"Example","settings":{"vnext":[{"address":"edge.example","port":443,"users":[{"id":"` + fixtureVLESS + `","encryption":"none"}]}]},"streamSettings":{"network":"ws","security":"tls","tlsSettings":{"serverName":"tls.example"},"wsSettings":{"host":"","headers":{"Host":"ws.example"},"path":"/one"}}}`
	chained := strings.Replace(out, `"tag":"Example"`, `"tag":"Private","proxySettings":{"tag":"other"}`, 1)
	multi := strings.Replace(out, `"encryption":"none"}]`, `"encryption":"none"},{"encryption":"none"}]`, 1)
	nodes, err := ImportVLESS(`{"outbounds":[` + out + `,` + out + `,` + chained + `,` + multi + `,{"protocol":"blackhole"}],"log":{"access":"/tmp/irrelevant"},"routing":{"rules":[{}]}}`)
	if err != nil || len(nodes) != 4 {
		t.Fatalf("import failed: %v", err)
	}
	v := nodes[0].Entry.Profile.VLESS
	if v == nil || v.Address != "edge.example" || v.TLS.ServerName != "tls.example" || v.WS.Host != "ws.example" || v.WS.Path != "/one" {
		t.Fatal("endpoint, TLS SNI and WS host must remain independent")
	}
	for _, node := range nodes[1:] {
		if node.Problem == "" || strings.Contains(node.Problem, fixtureVLESS) || node.Entry.Profile.VLESS != nil {
			t.Fatal("unsupported or duplicate node was retained or leaked a credential")
		}
	}
}

func TestImportRejectsMalformedOrUnsupportedURI(t *testing.T) {
	for _, params := range []string{
		"type=ws&security=reality", "type=grpc&security=tls&flow=xtls-rprx-vision",
		"security=tls&encryption=unknown", "security=tls&allowInsecure=1",
		"security=tls&security=reality", "security=tls&type=ws&path=%zz",
	} {
		_, err := ImportVLESS("vless://" + fixtureVLESS + "@edge.example:443?" + params)
		if err == nil || strings.Contains(err.Error(), fixtureVLESS) {
			t.Fatal("invalid input accepted or its UUID leaked")
		}
	}
}

package main

import "testing"

func TestMobileHelpers_AddressAndTLS(t *testing.T) {
	if got := sanitizeAddress("https://stand.example.com:443/"); got != "stand.example.com:443" {
		t.Errorf("sanitizeAddress https: got %q", got)
	}
	if got := sanitizeAddress("http://192.168.1.20:50051///"); got != "192.168.1.20:50051" {
		t.Errorf("sanitizeAddress http: got %q", got)
	}

	if !shouldUseTLS("stand.example.com:443", "AUTO") {
		t.Errorf("expected AUTO mode on :443 to enable TLS")
	}
	if shouldUseTLS("192.168.1.20:50051", "AUTO") {
		t.Errorf("expected AUTO mode on :50051 to disable TLS")
	}
	if !shouldUseTLS("192.168.1.20:50051", "ON") {
		t.Errorf("expected ON mode to force TLS")
	}
	if shouldUseTLS("stand.example.com:443", "OFF") {
		t.Errorf("expected OFF mode to disable TLS")
	}

	if creds := getTransportCredentials(true); creds.Info().SecurityProtocol != "tls" {
		t.Errorf("expected tls credentials, got %q", creds.Info().SecurityProtocol)
	}
	if creds := getTransportCredentials(false); creds.Info().SecurityProtocol != "insecure" {
		t.Errorf("expected insecure credentials, got %q", creds.Info().SecurityProtocol)
	}
}

func TestMobileHelpers_JsonFloatToInt(t *testing.T) {
	if v, ok := jsonFloatToInt(float64(3)); !ok || v != 3 {
		t.Errorf("float64(3): got (%d, %v)", v, ok)
	}
	if v, ok := jsonFloatToInt(int(7)); !ok || v != 7 {
		t.Errorf("int(7): got (%d, %v)", v, ok)
	}
	if v, ok := jsonFloatToInt(nil); ok || v != 0 {
		t.Errorf("nil: expected (0, false), got (%d, %v)", v, ok)
	}
	if v, ok := jsonFloatToInt("bad"); ok || v != 0 {
		t.Errorf("string: expected (0, false), got (%d, %v)", v, ok)
	}
}

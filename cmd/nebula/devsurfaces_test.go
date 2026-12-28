package main

import (
	"io"
	"log/slog"
	"strings"
	"testing"
)

func TestDevSurfacesRefusedBehindProxyUnlessLocalOnly(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cases := []struct {
		name  string
		env   map[string]string
		flags map[string]string
		want  string // "" = allowed
	}{
		{"off anywhere", nil, map[string]string{"addr": "0.0.0.0:8210", "base-path": "/n"}, ""},
		{"dev loopback plain refused", nil, map[string]string{"dev": "true"}, "NEBULA_DEV_LOCAL_ONLY"},
		{"dev loopback local only", map[string]string{"NEBULA_DEV_LOCAL_ONLY": "1"}, map[string]string{"dev": "true"}, ""},
		{"test loopback plain refused", map[string]string{"NEBULA_TEST_MODE": "1"}, nil, "NEBULA_DEV_LOCAL_ONLY"},
		{"test loopback local only", map[string]string{"NEBULA_TEST_MODE": "1", "NEBULA_DEV_LOCAL_ONLY": "1"}, nil, ""},
		{"dev flag local only", nil, map[string]string{"dev": "true", "dev-local-only": "true"}, ""},
		{"dev public", nil, map[string]string{"dev": "true", "addr": "0.0.0.0:8210"}, "not loopback"},
		{"dev base path", nil, map[string]string{"dev": "true", "base-path": "/n"}, "NEBULA_DEV_LOCAL_ONLY"},
		{"dev base path local only", map[string]string{"NEBULA_DEV_LOCAL_ONLY": "1"}, map[string]string{"dev": "true", "base-path": "/n"}, ""},
		{"test public", map[string]string{"NEBULA_TEST_MODE": "1"}, map[string]string{"addr": "0.0.0.0:8210"}, "not loopback"},
		{"test base path", map[string]string{"NEBULA_TEST_MODE": "1", "NEBULA_BASE_PATH": "/n"}, nil, "NEBULA_DEV_LOCAL_ONLY"},
		{"test proxy secret", map[string]string{"NEBULA_TEST_MODE": "1"}, map[string]string{"proxy-secret-file": "/x"}, "NEBULA_DEV_LOCAL_ONLY"},
		{"test alb", map[string]string{"NEBULA_TEST_MODE": "1"}, map[string]string{"alb-signer": "arn"}, "NEBULA_DEV_LOCAL_ONLY"},
		{"test proxy local only", map[string]string{"NEBULA_TEST_MODE": "1", "NEBULA_DEV_LOCAL_ONLY": "1"}, map[string]string{"proxy-secret-file": "/x"}, ""},
		{"local only does not excuse public bind", map[string]string{"NEBULA_TEST_MODE": "1", "NEBULA_DEV_LOCAL_ONLY": "1"}, map[string]string{"addr": "0.0.0.0:8210"}, "not loopback"},
	}
	for _, c := range cases {
		err := checkDevSurfaces(testmodeEnv(t, c.env, c.flags).Config, log)
		if c.want == "" && err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
		if c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: want %q, got %v", c.name, c.want, err)
		}
	}
}

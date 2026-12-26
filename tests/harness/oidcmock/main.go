// Command oidcmock runs core/server/auth/oidctest as a standalone mock identity provider for the browser test
// harness. It listens on an ephemeral 127.0.0.1 port, writes the client secret to --secret-file (mode 0600) and
// prints one JSON line {"issuer","clientId"} on stdout. It then reads commands from stdin, one per line:
//
//	user {"sub":"u1","email":"a@idp.test","groups":["g"]}   the user the next browser login signs in as
//	behave {"Expired":true}                                   misbehaviour switches (oidctest.Misbehave field names)
//
// and answers "ok" or "error: ..." per line. It exits when stdin closes.
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"

	"nebula.dev/nebula/core/server/auth/oidctest"
)

func main() {
	secretFile := flag.String("secret-file", "", "write the client secret here (required)")
	flag.Parse()
	if *secretFile == "" {
		fmt.Fprintln(os.Stderr, "oidcmock: --secret-file is required")
		os.Exit(2)
	}
	p, err := oidctest.Start("")
	if err != nil {
		fmt.Fprintln(os.Stderr, "oidcmock:", err)
		os.Exit(1)
	}
	defer p.Close()
	if err := os.WriteFile(*secretFile, []byte(p.ClientSecret), 0o600); err != nil {
		fmt.Fprintln(os.Stderr, "oidcmock:", err)
		os.Exit(1)
	}
	p.SetUser("default", map[string]any{"sub": "mock-user", "email": "user@idp.test", "email_verified": true})
	out, _ := json.Marshal(map[string]string{"issuer": p.URL, "clientId": p.ClientID})
	fmt.Println(string(out))
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		cmd, arg, _ := strings.Cut(strings.TrimSpace(sc.Text()), " ")
		switch cmd {
		case "user":
			var claims map[string]any
			if err := json.Unmarshal([]byte(arg), &claims); err != nil || claims["sub"] == nil {
				fmt.Println("error: user needs a JSON object with sub")
				continue
			}
			p.SetUser("default", claims)
		case "behave":
			var m oidctest.Misbehave
			if err := json.Unmarshal([]byte(arg), &m); err != nil {
				fmt.Println("error: " + err.Error())
				continue
			}
			p.Set(m)
		default:
			fmt.Println("error: unknown command " + cmd)
			continue
		}
		fmt.Println("ok")
	}
}

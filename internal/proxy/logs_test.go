package proxy

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
)

const sampleLog = `{"level":"info","msg":"starting","time":"2026-12-05T14:00:00Z"}
{"allow":true,"decision_reason":"host matched allowed domain in rule","inbound_remote_addr":"10.88.0.250:50000","msg":"CANONICAL-PROXY-DECISION","proxy_type":"connect","requested_host":"api.anthropic.com:443","status_code":200,"time":"2026-12-05T14:29:00Z"}
{"allow":false,"decision_reason":"default rule policy used","inbound_remote_addr":"10.88.0.250:50952","msg":"CANONICAL-PROXY-DECISION","proxy_type":"http","requested_host":"example.com","status_code":407,"time":"2026-12-05T14:29:10Z"}
{"allow":true,"inbound_remote_addr":"10.88.0.21:40000","msg":"CANONICAL-PROXY-DECISION","proxy_type":"connect","requested_host":"pypi.org:443","time":"2026-12-05T14:29:20Z"}
not json at all
{"allow":true,"inbound_remote_addr":"10.88.0.2500:1","msg":"CANONICAL-PROXY-DECISION","requested_host":"prefix-trap","time":"x"}
`

func TestFilterLog(t *testing.T) {
	var out bytes.Buffer
	if err := FilterLog(strings.NewReader(sampleLog), &out, "10.88.0.250", false); err != nil {
		t.Fatal(err)
	}
	want := "2026-12-05T14:29:00Z  ALLOW  CONNECT api.anthropic.com:443\n" +
		"2026-12-05T14:29:10Z  DENY   HTTP    example.com  (default rule policy used)\n"
	if out.String() != want {
		t.Errorf("got\n%s\nwant\n%s", out.String(), want)
	}

	out.Reset()
	if err := FilterLog(strings.NewReader(sampleLog), &out, "10.88.0.21", true); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), `{"allow":true,"inbound_remote_addr":"10.88.0.21:40000"`) || strings.Count(out.String(), "\n") != 1 {
		t.Errorf("raw: %q", out.String())
	}
}

func TestLogsArgsAndMissingContainer(t *testing.T) {
	d := &fakeDocker{status: "running"}
	p := newProxy(t, d)
	var args []string
	p.Stream = func(_ context.Context, w io.Writer, name string, a ...string) error {
		args = append([]string{name}, a...)
		_, err := io.WriteString(w, sampleLog)
		return err
	}
	var out bytes.Buffer
	if err := p.Logs(context.Background(), &out, "10.88.0.250", LogOptions{Follow: true, Since: "10m"}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(args, " "); got != "docker container logs --follow --since 10m sandy-proxy" {
		t.Errorf("args = %s", got)
	}
	if strings.Count(out.String(), "\n") != 2 {
		t.Errorf("out = %q", out.String())
	}

	p = newProxy(t, &fakeDocker{status: NotCreated})
	if err := p.Logs(context.Background(), &out, "10.88.0.250", LogOptions{}); err == nil || !strings.Contains(err.Error(), "no proxy logs") {
		t.Errorf("err = %v", err)
	}
}

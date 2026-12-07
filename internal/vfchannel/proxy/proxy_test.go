package proxy

import "testing"

func TestProxyWhitelist(t *testing.T) {
	p := Policy{Default: "http://openclash.ns.svc.cluster.local:1082", Hosts: []string{"openclash.ns.svc.cluster.local"}, MinPort: 1080, MaxPort: 1099}
	if _, e := p.Validate(""); e != nil {
		t.Fatal(e)
	}
	for _, u := range []string{"http://127.0.0.1:1082", "http://8.8.8.8:1082", "http://example.com:1082", "http://user:pass@openclash.ns.svc.cluster.local:1082", "http://openclash.ns.svc.cluster.local:1100", "http://openclash.ns.svc.cluster.local:1082/", "http://openclash.ns.svc.cluster.local:1082?", "http://openclash.ns.svc.cluster.local:1082#x"} {
		if _, e := p.Validate(u); e == nil {
			t.Fatalf("accepted %s", u)
		}
	}
}

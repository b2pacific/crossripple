package contract

import (
	"testing"

	"github.com/b2pacific/crossripple/internal/source"
)

func TestNetGateways(t *testing.T) {
	yarp := func(route, address string) string {
		return "{\"ReverseProxy\": {\n\"Routes\": {\"r\": {\"ClusterId\": \"Orders\", " + route + "}},\n\"Clusters\": {\"orders\": {\"Destinations\": {\"d\": {\"Address\": \"" + address + "\"}}}}}}"
	}
	ocelot := func(route string) string { return "{\"Routes\": [\n{" + route + "}]}" }
	const at = `"DownstreamHostAndPorts": [{"Host": "orders", "Port": 80}]`
	for what, tc := range map[string]struct{ src, want string }{
		"YARP":             {yarp(`"Match": {"Path": "/o/{**catch-all}"}`, "http://orders:8080"), "2 routes ANY /o @orders ->/o"},
		"a pattern":        {yarp(`"Match": {"Path": "/o/{**rest}"}, "Transforms": [{"PathPattern": "{**rest}"}]`, "http://orders/"), "2 routes ANY /o @orders"},
		"another pattern":  {yarp(`"Match": {"Path": "/o/{**rest}"}, "Transforms": [{"PathPattern": "/api/{**rest}"}]`, "https+http://orders"), "2 routes ANY /o @orders ->/api"},
		"without a prefix": {yarp(`"Match": {"Path": "o/{**rest}"}, "Transforms": [{"X": "y"}, {"PathRemovePrefix": "/O"}, {"PathPrefix": "/api"}]`, "http://orders"), "2 routes ANY /o @orders ->/api"},
		"everything":       {yarp(`"Match": {"Path": "{**rest}"}`, "http://orders/base"), "2 routes ANY / @orders ->/base"},
		"on this computer": {yarp(`"Match": {"Path": "/o/{**rest}"}`, "https://127.0.0.1:5001/"), "2 routes ANY /o @localhost:5001 ->/o"},
		"only a host":      {yarp(`"Match": {"Hosts": ["a"]}`, "http://orders"), ""},
		"a variable":       {yarp(`"Match": {"Path": "/o/{**rest}"}`, "http://#{HOST}#/"), ""},
		"no cluster":       {`{"ReverseProxy": {"Routes": {"r": {"ClusterId": "x", "Match": {"Path": "/o"}}}}}`, ""},
		"old lists":        {`{"ReverseProxy": {"Routes": [{"ClusterId": "a", "Match": {"Path": "/o"}}], "Clusters": [{"Id": "a", "Destinations": {"d": {"Address": "http://orders"}}}]}}`, "1 routes ANY /o @orders ->/o"},
		"comments":         {"\ufeff// a\n{\n\t/* b\n*/ \"reverseProxy\": {\"routes\": {\"r\": {\"clusterId\": \"a\", \"match\": {\"path\": \"/o\"}},}, // c\n\"clusters\": {\"a\": {\"destinations\": {\"d\": {\"address\": \"http://orders\"}}}}}} // ReverseProxy", ""},
		"Ocelot":           {ocelot(`"UpstreamPathTemplate": "/o/{all}", "DownstreamPathTemplate": "/api/o/{all}", ` + at), "2 routes ANY /o @orders ->/api/o"},
		"one path":         {ocelot(`"UpstreamPathTemplate": "/o/{id}", "DownstreamPathTemplate": "/api/o/{key}", ` + at), "2 routes ANY /o/{} @orders ->/api/o/{}"},
		"for everything":   {ocelot(`"UpstreamPathTemplate": "/{url}", "DownstreamPathTemplate": "/api/{url}", ` + at), "2 routes ANY / @orders ->/api"},
		"from a registry":  {ocelot(`"UpstreamPathTemplate": "/o", "DownstreamPathTemplate": "/", "ServiceName": "orders"`), "2 routes ANY /o @orders"},
		"two of them":      {ocelot(`"UpstreamPathTemplate": "/o", "DownstreamPathTemplate": "/o", "DownstreamHostAndPorts": [{"Host": "localhost", "Port": 1}, {"Host": "localhost", "Port": 2}, {"Host": "localhost", "Port": 1}]`), "2 routes ANY /o @localhost:1 ->/o\n2 routes ANY /o @localhost:2 ->/o"},
		"old name":         {"{\"ReRoutes\": [{\"UpstreamPathTemplate\": \"/o\", \"DownstreamPathTemplate\": \"/p\", " + at + "}]}", "1 routes ANY /o @orders ->/p"},
		"wrong":            {`{"Routes": {"DownstreamPathTemplate": [1]}, "ReRoutes": 1}`, ""},
		"another section":  {`{"Gate": {"Yarp": {"routes": {"r": {"clusterId": "a", "match": {"path": "/o"}}}, "clusters": {"a": {"destinations": {"d": {"address": "http://orders"}}}}}}}`, "1 routes ANY /o @orders ->/o"},
		"wrong YARP":       {`{"ReverseProxy": [{"Routes": 1}]}`, ""},
		"no JSON":          {`{"ReverseProxy": [`, ""},
	} {
		if what == "comments" {
			tc.want = "4 routes ANY /o @orders ->/o"
		}
		if got := links(Spec("Gate/appsettings.json", tc.src)); got != tc.want {
			t.Errorf("%s:\n%s\nwant\n%s", what, got, tc.want)
		}
	}
	if got := links(Spec("a.md", yarp(`"Match": {"Path": "/o"}`, "http://orders"))); got != "" {
		t.Errorf("a document: %s", got)
	}
}

func TestLaunchSettings(t *testing.T) {
	got := links(Spec("A/Properties/launchSettings.json", `{
"iisSettings": {"iisExpress": {"applicationUrl": "http://localhost:5000", "sslPort": 44300}},
"profiles": {
"A": {"applicationUrl": "https://localhost:5001;http://localhost:5000"},
"B": {"environmentVariables": {"ASPNETCORE_URLS": "http://+:5002"}},
"C": {"applicationUrl": "http://localhost"}}}`))
	if want := "2 named localhost:5000 @localhost:5000\n2 named localhost:44300 @localhost:44300\n4 named localhost:5001 @localhost:5001\n5 named localhost:5002 @localhost:5002"; got != want {
		t.Errorf("%s\nwant\n%s", got, want)
	}
	if got := links(Spec("launchSettings.json", `{"iisSettings": {"iisExpress": {"sslPort": 0}}}`)); got != "" {
		t.Error(got)
	}
}

// An address on the own computer is one of a client, or one to send people back to.
func TestOwnAddresses(t *testing.T) {
	rules, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	for src, want := range map[string]string{
		`c.BaseAddress = new Uri("http://localhost:5001");`:               "localhost:5001",
		`o.Authority = "https://localhost:5001/";`:                        "localhost:5001",
		`var baseUrl = "http://127.0.0.1:5001";`:                          "localhost:5001",
		`c.BaseAddress = new Uri("http://localhost");`:                    "",
		`o.RedirectUri = "https://localhost:5001/signin";`:                "",
		`p.WithOrigins("https://localhost:5001");`:                        "",
		`var x = new Client { PostLogoutUri = "http://localhost:5001" };`: "",
	} {
		got := ""
		for _, l := range rules.Extract(source.Parse("a.cs", []byte("class A { void F() { "+src+" } }")), nil) {
			if l.Rule == Address {
				got += l.Host
			}
		}
		if got != want {
			t.Errorf("%s: %q, want %q", src, got, want)
		}
	}
}

// Gateways in .NET take paths in any case, others do not.
func TestThroughAnyCase(t *testing.T) {
	use, _ := httpLink(Uses, "GET", "/Orders/1/items")
	for rule, want := range map[string]bool{yarpRule: true, ocelotRule: true, "nginx": false} {
		r, _ := httpLink(Routes, "", "/orders")
		r.Rule, r.To, r.Host = rule, "/api", "orders"
		if got, ok := Through(use, r); ok != want || ok && got.Path != "/api/{}/items" {
			t.Errorf("%s: %v %s", rule, ok, got.Path)
		}
	}
}

func FuzzNetSettings(f *testing.F) {
	f.Add(`{"ReverseProxy": {"Routes": {"r": {"ClusterId": "a", "Match": {"Path": "/o/{**x}"}, "Transforms": [{"PathRemovePrefix": "/o"}]}}, "Clusters": {"a": {"Destinations": {"d": {"Address": "http://a:1/b"}}}}}}`)
	f.Add(`{"Routes": [{"UpstreamPathTemplate": "/o/{x}", "DownstreamPathTemplate": "/{x}", "DownstreamHostAndPorts": [{"Host": "a", "Port": 1}]}]} // a`)
	f.Add(`{"profiles": {"a": {"applicationUrl": "http://localhost:1"}}}`)
	f.Fuzz(func(_ *testing.T, text string) {
		netSettings("appsettings.json", text)
		netSettings("launchSettings.json", text)
		appAddresses("appsettings.json", text)
	})
}

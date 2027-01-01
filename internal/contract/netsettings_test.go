package contract

import (
	"testing"

	"github.com/b2pacific/crossripple/internal/source"
)

func TestNetSettingUses(t *testing.T) {
	for src, want := range map[string]string{
		`var a = builder.Configuration["Urls:Orders"];`:                           "key urls:orders",
		`var a = _config.GetValue<string>("Orders");`:                             "key orders",
		`var a = Configuration.GetSection("Urls").GetSection("Orders")["Base"]!;`: "key urls:orders:base",
		`var a = configuration!.GetSection("Urls").GetValue<Uri>("Orders");`:      "key urls:orders",
		"c.BaseAddress =\n  new Uri(Configuration[\"Orders\"]);":                  "key orders",
		"await http.PostAsync($\"{_configuration[\"Orders\"]}/a\", x);":           "key orders",
		`c.BaseAddress = new Uri(settings.Value.OrdersUrl);`:                      "property ordersurl",
		`o.Authority = jwt.Authority;`:                                            "property authority",
		`var c = GrpcChannel.ForAddress(options.OrdersAddress);`:                  "property ordersaddress",
		`c.BaseAddress = new(settings.OrdersUrl!);`:                               "property ordersurl",
		`c.BaseAddress = new Uri(settings.Name);`:                                 "",
		`x.Address = person.Street;`:                                              "",
		`var a = Configuration.GetValue<bool>("Orders");`:                         "",
		`// var a = Configuration["Orders"];`:                                     "",
		`o.RedirectUri = Configuration["Shop"];`:                                  "",
		`p.WithOrigins(Configuration["Shop"]);`:                                   "",
		"p.WithOrigins(\n  Configuration[\"Shop\"]);":                             "",
		`var a = Configuration["Jwt:Issuer"];`:                                    "",
		`var a = Configuration["ClientUrl"];`:                                     "",
	} {
		got := ""
		for _, l := range netSettingUses(source.Parse("a.cs", []byte("class A { void F() {\n"+src+"\n} }"))) {
			got += l.Method + " " + l.Key
			if l.Symbol != "A.F" {
				t.Errorf("%s: in %q", src, l.Symbol)
			}
		}
		if got != want {
			t.Errorf("%s: %q, want %q", src, got, want)
		}
	}
	if got := netSettingUses(source.Parse("a.py", []byte(`a = config["Orders"]`))); got != nil {
		t.Errorf("Python: %v", got)
	}
}

func TestAppAddresses(t *testing.T) {
	got := ""
	for _, l := range appAddresses("A/appsettings.Development.json", "{\n// \"Old\": \"http://old\",\n\"Urls\": {\"Orders\": \"http://orders/\", \"Name\": \"a\"},\n\"All\": [\"http://a\"], \"Cart\": \"https+http://cart\",}") {
		got += l.Key + " " + l.To + "\n"
	}
	if want := "urls:orders http://orders/\ncart https+http://cart\n"; got != want {
		t.Errorf("%s\nwant\n%s", got, want)
	}
	for _, p := range []string{"settings.json", "appsettings.yml", "myappsettings.json"} {
		if got := appAddresses(p, `{"A": "http://a"}`); got != nil {
			t.Errorf("%s: %v", p, got)
		}
	}
}

func TestAddressOf(t *testing.T) {
	for in, want := range map[string]string{
		"http://orders/api/": "orders /api", "https://localhost:5001": "localhost:5001 /", "http://localhost/": "", "http://#{HOST}#/": "", "https+http://cart:80": "cart /",
	} {
		got := ""
		if l, ok := AddressOf(in); ok {
			got = l.Host + " " + l.Path
		}
		if got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
}

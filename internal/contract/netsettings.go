package contract

import (
	"path/filepath"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/b2pacific/crossripple/internal/source"
)

// Code in .NET gets addresses from appsettings.json by their key. The methods of
// the links for that, whose kind is NetSetting and whose role is IsType.
const (
	NetSetting = "net-setting"
	Setting    = "setting"  // Key has the key in small letters, To the address
	ByKey      = "key"      // the code uses the setting with this key
	ByProperty = "property" // the code uses a property with the name of the last part of the key
)

// Configured is the rule of the links that are made of them.
const Configured = "address-setting"

// IsAddress says whether a rule gives uses for which only the address is known.
func IsAddress(rule string) bool { return rule == Address || rule == Configured }

var (
	appSettings = regexp.MustCompile(`(?i)^appsettings(\.[\w.-]+)?\.json$`)
	netRead     = regexp.MustCompile(`(?i:config(?:uration)?)!?((?:\s*\??\.\s*(?:GetSection|GetRequiredSection|GetValue\s*<\s*(?:string|Uri)\s*\??\s*>|GetRequiredValue)\(\s*"[^"\n]+"\s*\)!?|\s*\??\[\s*"[^"\n]+"\s*\])+)`)
	netKey      = regexp.MustCompile(`"([^"\n]+)"`)
	netProperty = regexp.MustCompile(`(?:\b(?:BaseAddress|Address|Authority|BaseUrl|BaseUri)\s*=\s*|\bForAddress\(\s*)(?:new\s*(?:Uri\s*)?\(\s*)?\w+(?:\.\w+)*\.(\w*(?i:url|uri|address|authority|endpoint|host))\s*[!)]*\s*[;,})]`)
	// notCalled are names of addresses that a program only tells others, such as
	// where people go after a login, or whose requests it allows.
	notCalled = regexp.MustCompile(`(?i)redirect|logout|origin|cors|callback|issuer|audience|return_?ur[li]|client_?(ur[li]|app)|front`)
)

// appAddresses are the addresses in appsettings.json.
func appAddresses(path, text string) (out []Link) {
	if !appSettings.MatchString(filepath.Base(path)) || !strings.Contains(text, "://") {
		return nil
	}
	root, ok := netJSON(text)
	if !ok {
		return nil
	}
	var walk func(key string, s setting, depth int)
	walk = func(key string, s setting, depth int) {
		if v := strings.TrimSpace(s.text()); webAddress.MatchString(v) {
			out = append(out, Link{Kind: NetSetting, Role: IsType, Method: Setting, Key: strings.ToLower(key), To: v, Line: s.Line, Rule: "appsettings"})
		}
		if s.Node == nil || s.Kind != yaml.MappingNode || depth > 20 {
			return
		}
		s.each(func(name string, v setting) {
			if key != "" {
				name = key + ":" + name
			}
			walk(name, v, depth+1)
		})
	}
	walk("", root, 0)
	return out
}

// netSettingUses finds where the code gets an address from the settings:
// configuration["Services:Orders"], or options.Authority = settings.LoginUrl
func netSettingUses(f *source.File) (out []Link) {
	if f.Lang != "csharp" {
		return nil
	}
	add := func(at int, method, key string) {
		start := 1 + strings.LastIndexAny(f.Text[:at], ";{}\n")
		if start > 0 && f.Text[start-1] == '\n' { // the name can be in the line before
			start = 1 + strings.LastIndexAny(f.Text[:start-1], ";{}")
		}
		line := f.Text[1+strings.LastIndexByte(f.Text[:at], '\n') : at]
		if strings.Contains(strings.ReplaceAll(line, "://", ""), "//") || notCalled.MatchString(f.Text[start:at]) || notCalled.MatchString(key) {
			return
		}
		l := Link{Kind: NetSetting, Role: IsType, Method: method, Key: strings.ToLower(key), Line: 1 + strings.Count(f.Text[:at], "\n"), Rule: "appsettings"}
		for _, s := range f.Symbols {
			if s.From <= at && at < s.To {
				l.Symbol = s.Full
			}
		}
		out = append(out, l)
	}
	for _, m := range netRead.FindAllStringSubmatchIndex(f.Text, -1) {
		var parts []string
		for _, k := range netKey.FindAllStringSubmatch(f.Text[m[2]:m[3]], -1) {
			parts = append(parts, k[1])
		}
		add(m[0], ByKey, strings.Join(parts, ":"))
	}
	for _, m := range netProperty.FindAllStringSubmatchIndex(f.Text, -1) {
		add(m[2], ByProperty, f.Text[m[2]:m[3]])
	}
	return out
}

// AddressOf is the use of an address in the settings.
func AddressOf(address string) (Link, bool) {
	l, _ := httpLink(Uses, "", address)
	_, rest, _ := strings.Cut(address, "://")
	host, _, _ := strings.Cut(rest, "/")
	host, port, _ := strings.Cut(host, ":")
	l.Host, l.Rule = netHost(host, port), Configured
	return l, l.Host != "" && l.Host != "localhost"
}

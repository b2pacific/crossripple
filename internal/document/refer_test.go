package document

import (
	"strings"
	"testing"
)

func TestRefs(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	for text, want := range map[string]string{
		"Fixes PAY-12, (PAY-13) and PAY-12 again. UTF-8 and SHA-256.": "pay-12 pay-13",
		"feature/PAY-12-retry":                                                                    "pay-12",
		"https://acme.atlassian.net/browse/PAY-12?x=1":                                            "pay-12",
		"pay-12, PAY-0 and Version-2":                                                             "",
		"Fixes #7 (#8), not a#9 or # 10 or #abc":                                                  "acme/orders#7 acme/orders#8",
		"See Acme/web#3.":                                                                         "acme/web#3",
		"https://github.com/Acme/web.js/pull/3/files#r1":                                          "acme/web.js#3",
		"https://github.com/acme/web/issues/4":                                                    "acme/web#4",
		"/wiki/spaces/ENG/pages/11/Refund+policy":                                                 "confluence:11",
		"/wiki/spaces/~ann/blog/2026/01/02/12/News":                                               "confluence:12",
		"/wiki/pages/viewpage.action?pageId=13&x=1":                                               "confluence:13",
		"[a](https://www.notion.so/acme/Refunds-" + id + ")":                                      "notion:" + id,
		"https://acme.slack.com/archives/C1/p1700000000000100":                                    "slack:c1:1700000000.000100",
		"https://acme.slack.com/archives/C1/p1700000009000200?thread_ts=1700000000.000100&cid=C1": "slack:c1:1700000000.000100",
		"(https://docs.google.com/document/u/0/d/1AbCdEfGhIjKlMnOpQrStUv_-x/edit#heading=h.1)":    "drive:1abcdefghijklmnopqrstuv_-x",
		"https://drive.google.com/open?id=1AbCdEfGhIjKlMnOpQrStUvx":                               "drive:1abcdefghijklmnopqrstuvx",
		"https://docs.google.com/document/d/e/2PACX-1vAbCdEfGhIjKlMnOp/pub":                       "",
		"https://app.notion.com/p/" + id + "?pvs=4":                                               "notion:" + id,
	} {
		var got []string
		for _, m := range Refs(text, "acme/orders") {
			got = append(got, m.Key)
		}
		if s := strings.Join(got, " "); s != want {
			t.Errorf("%s: %s", text, s)
		}
	}
	if got := Refs("a\n#7 PAY-1", ""); len(got) != 1 || got[0].Line != 2 {
		t.Error(got)
	}
}

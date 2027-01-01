package index_test

import (
	"strings"
	"testing"

	"github.com/b2pacific/crossripple/internal/query"
	"github.com/b2pacific/crossripple/internal/storetest"
)

// The topics of Spring Cloud Stream are in the settings, and the code has other
// names for them.
func TestStream(t *testing.T) {
	const (
		pkg = "import org.springframework.cloud.stream."
		in  = "spring.cloud.stream.bindings."
	)
	s := storetest.Open(t)
	root := t.TempDir()
	files := map[string]string{
		"shop/pom.xml": "<a/>", "mail/pom.xml": "<a/>", "old/pom.xml": "<a/>", "stock/pom.xml": "<a/>",
		// Functions, with a name for the topic or without one.
		"shop/Shop.java":  pkg + "function.StreamBridge;\nclass Shop {\n  void buy() { streamBridge.send(\"bought-out-0\", x); }\n  void stop() { this.streamBridge.send(Names.STOPPED, x); }\n  void other() { mail.send(\"no\", x); streamBridge.send(name, x); }\n}\n",
		"shop/Names.java": "interface Names { String STOPPED = \"stopped\"; }\n",
		"shop/src/main/resources/application.properties": "# " + in + "x-in-0.destination=no\n" + in + "bought-out-0.destination=orders\n" + in + "tick-out-0.destination=${TICKS:ticks}\n",
		"shop/Tick.java": "class Tick {\n  Supplier<String> tick() { return x; }\n}\n",
		"mail/Mail.java": "class Mail {\n  Consumer<Order> mail() { return o -> write(o); }\n  void write(Order o) { }\n}\n",
		"mail/src/main/resources/application.yml": "spring:\n  cloud.stream:\n    bindings:\n      mail-in-0:\n        destination: orders, stopped\n      gone-in-0.destination: ticks\n      hidden-in-0.destination: ${X}\n",
		"mail/src/test/resources/application.yml": "spring.cloud.stream.bindings.mail-in-0.destination: test\n",
		// Interfaces for the channels.
		"old/Old.java":                           pkg + "annotation.*;\n" + pkg + "messaging.Sink;\nclass Old {\n  @StreamListener(target = Sink.INPUT)\n  void read(Order o) { channels.toStock().send(o); }\n}\n",
		"old/Channels.java":                      pkg + "annotation.Output;\ninterface Channels {\n  String STOCK = \"to-stock\";\n  @Output(STOCK)\n  MessageChannel toStock();\n}\n",
		"old/src/main/resources/application.yml": "spring:\n  cloud:\n    stream:\n      bindings.input.destination: orders\n      bindings:\n        to-stock:\n          destination: stock\n",
		"stock/Stock.java":                       pkg + "annotation.StreamListener;\nclass Stock {\n  @StreamListener(\"stock\")\n  void take() { }\n}\n",
	}
	// Other names: for the bridge, for the channel of a function, and a function that an
	// interface has too.
	files["more/pom.xml"] = "<a/>"
	files["more/More.java"] = pkg + "function.StreamBridge;\nclass More implements Port {\n  StreamBridge source;\n  void go() { source.send(\"output\", x); }\n  public Consumer<X> take() { return x; }\n  Consumer<X> input() { return x; }\n  Supplier<X> make() { return x; }\n}\n"
	files["more/Port.java"] = "interface Port {\n  Consumer<X> take();\n}\n"
	files["more/src/main/resources/application.properties"] = in + "output.destination=m1\n" + in + "input.destination=m2\n" + in + "take-in-0.destination=m3\nspring.cloud.stream.function.bindings.make-out-0=made\n" + in + "made.destination=m4\n"
	// Two channels whose methods have the same name.
	files["two/pom.xml"] = "<a/>"
	files["two/A.java"] = pkg + "annotation.Output;\ninterface A {\n  @Output(\"to-a\")\n  MessageChannel output();\n}\n"
	files["two/B.java"] = pkg + "annotation.Output;\ninterface B {\n  @Output(\"to-b\")\n  MessageChannel output();\n}\n"
	files["two/Spring.java"] = pkg + "messaging.Source;\nclass Spring {\n  Source source;\n  void e(A x) { x.output().send(m); }\n  void f() { source.output().send(m); }\n}\n"
	files["two/Two.java"] = "class Two {\n  private A field;\n  void a(A x) { x.output().send(m); }\n  void b(B x) { x.output().send(m); }\n  void c() { this.field.output().send(m); }\n  void d() { other.output().send(m); }\n}\n"
	storetest.Write(t, root, files)
	check := func(what, want string) {
		t.Helper()
		storetest.Index(t, s, "all", root)
		var got string
		if err := s.QueryRow(t.Context(), `SELECT string_agg(concat_ws(' ', f.service, l.role, l.key, l.symbol, f.path || ':' || l.line, CASE WHEN l.symbol_id IS NULL THEN 'no symbol' END), E'\n' ORDER BY f.service, l.role, l.key COLLATE "C", l.line)
			FROM link l JOIN file f ON f.id = l.file_id WHERE l.kind = 'topic'`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%s:\n%s\nwant\n%s", what, got, want)
		}
	}
	const rest = `
more provides m1 More.go more/More.java:4
more provides m4 More.make more/More.java:7
more uses m2 More.input more/More.java:6
more uses m3 More.take more/More.java:5
old provides stock Old.read old/Old.java:5
old uses orders Old.read old/Old.java:4
shop provides orders Shop.buy shop/Shop.java:3
shop provides stopped Shop.stop shop/Shop.java:4
shop provides ticks Tick.tick shop/Tick.java:2
stock uses stock Stock.take stock/Stock.java:3
two provides output Spring.f two/Spring.java:5
two provides to-a Two.a two/Two.java:3
two provides to-a Spring.e two/Spring.java:4
two provides to-a Two.c two/Two.java:5
two provides to-b Two.b two/Two.java:4`
	mail := `mail uses orders Mail.mail mail/Mail.java:2
mail uses stopped Mail.mail mail/Mail.java:2
mail uses ticks gone mail/src/main/resources/application.yml:6 no symbol`
	check("first", mail+rest)
	check("nothing changed", mail+rest)

	im, err := query.Reader{Store: s}.Impact(t.Context(), "", "Shop.buy")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(im.Services, " "); got != "mail old stock" {
		t.Errorf("impact: %q", got)
	}

	// Only the settings change.
	storetest.Write(t, root, map[string]string{"mail/src/main/resources/application.yml": "spring.cloud.stream.bindings.mail-in-0.destination: stock\n"})
	check("another topic", "mail uses stock Mail.mail mail/Mail.java:2"+rest)
}

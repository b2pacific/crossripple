# Rules

A rule tells crossripple how one library declares an endpoint or a topic, or how it calls one. The built-in rules are in [internal/contract/rules](../internal/contract/rules). To add your own, put `.yaml` files in a folder and set `RULES_DIR` to it. They are used together with the built-in ones.

Say your company has an HTTP client of its own:

```java
shopHttp.fetch("orders", "/orders/" + id);
```

This rule finds it:

```yaml
id: shop-http
languages: [java]
needs: [com.example.shophttp]     # one of these texts must be in the file
kind: http
role: uses
call: [fetch]
receiver: (?i)shophttp$           # what stands before the name of the function
path: ["1"]                       # the second argument
method: ["=GET"]
```

Files can hold more than one rule, with `---` between them.

| Field | Meaning |
|---|---|
| `id` | name of the rule; each link says which rule found it |
| `languages` | `java`, `csharp`, `python`, `go`, `javascript`, `typescript` |
| `needs`, `without` | texts that must, or must not, be in the file |
| `kind` | `http` or `topic` |
| `role` | `provides` for a handler or a writer of messages, `uses` for a caller or a reader |
| `annotation` | names of annotations, decorators or attributes |
| `call` | names of functions; use one of `annotation`, `call` and `literal`. `*` stands for any text |
| `literal` | types of Go whose values have the topic or the path, such as `kafka.Message`; instead of `call` |
| `receiver` | regular expression for what stands before the name |
| `path` | where the path or the topic is: `"0"` is the first argument, `url` a named one, `"1.topic"` a field of the second |
| `default` | the path if there is none, as in `@GetMapping` without a text |
| `method` | where the HTTP method is, the first that fits: like `path`, or `name` (the name of the function, as in `client.get`), `receiver`, `path` (as in `"GET /orders"`), or a fixed one such as `"=GET"` |
| `class` | annotations of the class whose path stands in front |
| `inside`, `outside` | annotations that the class of the function must have, or must not have |
| `rooted` | `true` if a path that begins with `/` does not get the one of the class in front |
| `beside`, `unless` | other annotations of the same function: those that can have the path, and those for which the rule is not used |
| `base` | arguments that a client is made with and that have the address of all its calls, such as `base_url` |
| `service` | annotation of the class that names the service, as in `@FeignClient("orders")`; its `path` stands in front of all others |
| `group`, `group_path` | functions that make a group of routes, and where its path is |
| `handler` | `true` if an argument is the function that answers |

Paths do not have to be plain texts. crossripple puts together texts, templates, formats, constants (also from other files of the repository), settings with a default, and small functions that only build an address. Every part that it cannot know becomes `{}`. Routers of Express, FastAPI and Flask get the path that they are mounted at, and clients the address that they are made with, also if that is in another file.

gRPC, Dubbo, Next.js, generated clients and the configuration of gateways need more than a rule. They are in the code, in [internal/contract](../internal/contract).

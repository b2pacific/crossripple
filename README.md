# crossripple

**What breaks in the other repositories if I change this endpoint?**

crossripple reads the code of many repositories and joins them: who answers `GET /orders/{id}` and who calls it, who writes to a topic and who reads from it, which gRPC client talks to which server. Then it follows a change across services and shows the file and line for every step. People use it on a web page or in the terminal, and coding agents use it over MCP.

It also reads [documents](#documents): PDF, Office files, web pages and mail. They are found by the same search, and `impact` says which of them speak of what you change.

![A map of the services in Google's Online Boutique, with the links of the cart service](docs/images/map.png)

```console
$ crossripple impact CartService/GetCart
CartService.GetCart  microservices-demo/src/cartservice/src/services/CartService.cs:40  provides CartService/GetCart
  checkoutService.getUserCart  microservices-demo/src/checkoutservice/main.go:332  uses CartService/GetCart
    checkoutService.prepareOrderItemsAndShippingQuoteFromCart  microservices-demo/src/checkoutservice/main.go:297  calls it
      checkoutService.PlaceOrder  microservices-demo/src/checkoutservice/main.go:238  calls it
        frontendServer.placeOrderHandler  microservices-demo/src/frontend/handlers.go:354  uses CheckoutService/PlaceOrder
…
```

That is a C# method, called by Go, called by Go in another service.

## How well does it work?

It was measured on 54 public projects against their own deployment files ([details](docs/results.md)):

- On **twenty-three projects that nothing was changed for**, it finds **147 of 158** links between services. Projects that showed a problem are not among them.
- On the thirty-one projects that led to improvements, it finds 227 of 261. That number is flattering, as the code was corrected with them.
- On the last three that were added, it found 18 of 40 at first. That is what a new kind of project can look like.

So expect gaps at the start, mostly where a team has its own HTTP wrapper or keeps addresses in a configuration repository. A [rule of a few lines](docs/rules.md) closes the first kind. An empty answer means "nothing was found", not "nothing depends on it", and every link says how sure it is and why.

## Start

You need Go 1.27, a C compiler and Docker.

```sh
git clone https://github.com/b2pacific/crossripple && cd crossripple
make db build

./bin/crossripple index ~/code/orders      # once for each repository
./bin/crossripple index ~/code/web
./bin/crossripple index ~/wiki handbook     # a folder with documents, and a name for it

./bin/crossripple impact "GET /orders/{id}"
./bin/crossripple about PAY-12             # pull requests, pages and code for an issue
./bin/crossripple map                      # which service needs which
./bin/crossripple lost                     # calls for which no endpoint was found
./bin/crossripple search "where is the shipping cost calculated"
./bin/crossripple serve                    # http://127.0.0.1:8080
```

Run `index` again after changes. It reads only the files that changed. A repository has the name of its folder; if two folders have the same name, put another one behind the path.

### Before you merge

`diff` compares a folder with the commit at which its branch began, and says what the change does to the other repositories in the index:

```console
$ crossripple diff ~/code/catalogue
catalogue, compared with fe48c63864ee

Breaks, as it was removed or has another name:
  GET /product/{}  was catalogue/server.js:82
    used by getProduct  cart/server.js:362
```

It also lists new calls for which no endpoint was found, and places in other services that depend on a function that changed. Changes that are not committed count too. The index stays as it is.

- `crossripple diff PATH BASE` compares with another branch or commit.
- `-repo NAME` is for a folder whose name is not the one in the index, such as a worktree.
- `-exit-code` ends with 2 if there is a new call to nothing, or if something breaks that is at least 50% sure. For CI, use it with `-json`, the whole history (`fetch-depth: 0`), and a `DATABASE_URL` with an index of the other repositories, in which it must be allowed to write.

It compares the fields of JSON too: those of structs, classes, records, models and interfaces, and of objects written in an answer, such as `res.json({ … })`. It says when a field is gone, has another type, or is needed in requests now, and shows the line where a caller has its name:

```console
Fields that changed, and that callers seem to need:
  price was decimal and is string  eShop/src/Catalog.API/Model/CatalogItem.cs:16
    of GET /api/catalog/items/{}
      used by CatalogService.GetCatalogItem  eShop/src/WebAppComponents/Services/CatalogService.cs:14 (50% sure), which has the name in src/WebAppComponents/Catalog/CatalogItem.cs:7
```

This goes by names, and does not follow values. An answer is only compared if the code of its handler, or of a function that it calls, says which type or object it is.

The fields in OpenAPI and `.proto` files are compared as well. In `.proto` files, a field with another name or another number counts too. Whose callers are meant depends on the repository:

- If it has the server, they are the callers of this server.
- If it has neither the server nor a client, as a repository with all `.proto` files of a company, they are all callers in the index.
- If it only has a client, the file is a copy of what belongs to others, and is not compared.

An endpoint or a method that is gone from such a file is reported for the same callers, unless it is in another file now. If the code of the repository still has an HTTP endpoint, its callers go on to work, and it is not reported. A gRPC server cannot answer a method that is not in the file.

What a file names with an address on the internet is not read.

### Documents

`index` takes any folder, also one without code: a shared drive that is on your computer, or an export of a wiki. Each document becomes text with its headings, pages, slides or sheets, and is cut there for the search.

```console
$ crossripple search -only docs "how long do customers have to return something"
handbook/refunds.docx:1-7  Refund policy
$ crossripple impact "POST /refunds"
…
Documents that speak of it:
  handbook/refunds.docx:5  Refund policy (names POST /refunds)
```

- **PDF, Word, PowerPoint, Excel and mail** (`.pdf`, `.docx`, `.pptx`, `.xlsx`, `.eml`) are read everywhere, also in repositories. Markdown and other text always was.
- **HTML and CSV** are documents only in folders that are not in git. In a repository they are a part of the program: pages stay as they are, and tables are left out.
- `impact` compares the endpoints, topics and names of functions that a document has with the code. It does not know if a document is right, only that someone should look.
- What could not be read is said after `index`: scans, as there is no text recognition, and files with a password. Pictures, comments, and the attachments of mail are not read. Neither are the old formats `.doc`, `.ppt` and `.xls`.
- Line numbers of such a document are the ones of its text, which `read_file` and the web page show.

A folder counts as a repository for the [access](#access) of a token, so keep what only some people may read in a folder of its own.

### Issues and pull requests

They often say why the code is as it is:

```sh
./bin/crossripple index github:acme/orders     # the first time all, later what is new
./bin/crossripple search -only docs "why do we retry refunds"
```

Each issue and pull request becomes a text with its state, its description and its comments, also those on lines of code. The name in the index is `acme/orders`, apart from the one of the code, so a token must name it too. That matters if the issues are private.

- crossripple takes the token from `GITHUB_TOKEN`, or from `gh` if you are logged in there. It only needs to read issues and pull requests, and nothing is written to GitHub. For GitHub Enterprise, set `GITHUB_API_URL`.
- The texts are kept in the cache folder of your account on this computer (`~/.cache/crossripple`, or `~/Library/Caches/crossripple` on a Mac), and `remove` deletes them.
- In Docker, they are in `/data`. Give the containers that index and the one that serves the same volume there, such as `-v crossripple:/data`, and `GITHUB_TOKEN`, as there is no `gh`. The same goes for the sources below and their tokens.
- What was deleted on GitHub stays until you run `index -full github:acme/orders`.
- If an error or the limit of requests stops it, run it again without `-full`: it goes on from there.
- `impact` also shows the last five pull requests that touch the files of what you change, open ones too. For this, index the clone as well: both belong together if a remote of the clone is `acme/orders`. It goes by files, not by functions, and by the names that they have now. Pull requests with more than 100 files, and those closed without a merge, do not count. This needs a token.
- A search shows at most two comments of one issue before it goes on to others.
- Comments and pull requests of bots are left out. The text above a review and discussions are not read yet.

### Commit messages

```sh
./bin/crossripple index commits:~/code/orders     # in the index it is commits/orders
```

They are read from the clone, so this needs no token and no network. Commits say why something changed also where nobody uses pull requests, and they lead from the code to its issues: `impact` shows the last commits that touch the same files, with the issues that they name, and `about PAY-12` shows the commits for an issue. `about 3f2a9c1` works too.

- It takes the main branch as it was at the last `git fetch`, and the last 20,000 commits. Later runs read only what is new.
- Index the clone itself as well. Both belong together by the folder of git, whatever server it came from.
- If a commit names a pull request that is in the index, `impact` shows only the pull request.
- Messages of one or two words and merges of branches are left out, unless they name an issue. Commits of bots always are. Commits with more than 100 files can be found, but do not count for `impact`.

### Jira, Confluence and Notion

```sh
export ATLASSIAN_URL=https://acme.atlassian.net ATLASSIAN_EMAIL=bot@acme.com ATLASSIAN_TOKEN=...
./bin/crossripple index jira:PAY              # a project
./bin/crossripple index confluence:ENG        # a space, with its blog

export NOTION_TOKEN=...
./bin/crossripple index notion:handbook       # the pages shared with this token; the name is yours
```

They work like GitHub: the first run reads everything, later ones what is new, and a page or an issue that is gone also leaves the index. In the index they are `jira/PAY`, `confluence/ENG` and `notion/handbook`. If a page names an endpoint, `impact` shows it.

**Everybody who may ask about such a name sees all of it.** crossripple does not know who may open which page. So take an account that sees only what all of them may see. Issues with a security level, and comments for one role or group, are left out. Pages with restrictions in Confluence are not, if the account can open them.

- For Atlassian, make an [API token](https://id.atlassian.com/manage-profile/security/api-tokens) without scopes. Only the cloud works, and not Jira or Confluence on a server of your own. Without a token, public sites can be read.
- For Notion, make a [connection](https://app.notion.com/developers/connections) that may read content and comments, and share the top pages with it. Pages below them are then shared too. Notion allows about three requests in a second, and each page needs two, so a thousand pages take around ten minutes the first time. If that stops, the next run goes on from there.
- Jira comments made by apps are left out. Attachments, whiteboards and archived pages are not read. In Notion, open comments on a page are read when the page itself changed, and those on a single paragraph are not.
- `index -full` reads everything again, for changes that a service does not report.

### Google Drive

```sh
export GOOGLE_APPLICATION_CREDENTIALS=~/crossripple-key.json
./bin/crossripple index drive:https://drive.google.com/drive/folders/1AbC... handbook
```

It reads Docs, Sheets and Slides, and PDF, Office files, mail, HTML and text, in the folder and in all below it. Shared drives work too. Later runs get only what changed, and a file that was deleted or moved out of the folder leaves the index.

- In a project of your own in the [Google Cloud console](https://console.cloud.google.com), switch on the Google Drive API and make a service account with a key. It needs no role there. Then share the folder with the mail address of this account, as a viewer. It sees nothing else. The key is a secret like a password.
- If your company does not allow keys, other [default credentials](https://cloud.google.com/docs/authentication/application-default-credentials) work as well, if they have the scope `drive.readonly`.
- **Everybody who may ask about the name sees all of it**, also files in the folder that only some people can open, if the account can.
- Comments, pictures, drawings, forms and shortcuts are not read. Neither are files whose owner does not allow downloads, and Docs, Sheets and Slides of more than 10 MB. `index` says which ones.

### Slack

```sh
export SLACK_TOKEN=xoxb-...
./bin/crossripple index slack:payments        # one channel; in the index it is slack/payments
```

A thread becomes a document with its address. What is said outside of threads is kept by day, and cut where nobody wrote for an hour. If a message names `PAY-12` or links to a page, `about` shows the thread there.

- [Make an app](https://api.slack.com/apps) for your own workspace, with the bot scopes `channels:read`, `channels:history` and `users:read`, and for private channels also `groups:read` and `groups:history`. Install it, and invite it to each channel that it should read. It sees no others, and never direct messages.
- **Everybody who may ask about the channel sees all of it**, also if it is a private one. In a channel that is shared with other companies, their messages are read too. Tell the people in it, and look at the rules of your company first.
- Each run lists the whole channel, so messages that were changed or deleted are right in the index afterwards. Slack allows about 50 requests in a minute, and each thread needs one the first time: a thousand threads take around 20 minutes. If that stops, the next run goes on from there.
- A change of an old reply is seen only when the thread has a new or a deleted one, or with `index -full`.
- What bots write is left out, except where people answer to it, such as an alarm. Files are only named, not read.
- What Slack does not show any more, as on a free plan after some time, also leaves the index.

### Keep it up to date

Write down once what belongs in the index, and `sync` reads all of it:

```yaml
# crossripple.yaml
- ~/code/orders
- commits:~/code/orders
- github:acme/orders
- jira:PAY
- slack:payments
- from: drive:https://drive.google.com/drive/folders/1AbC...
  name: policies
- from: ~/wiki
  name: handbook
```

```sh
./bin/crossripple sync                 # or: sync PATH/OF/FILE.yaml
0 * * * *  . ~/.crossripple.env && crossripple sync ~/crossripple.yaml     # with cron, each hour
```

- If one source fails, its old state stays, and the others go on. The command then ends with 1 and says which ones were not updated.
- Tokens stay in the environment, as above, and not in this file. Cron does not know those of your shell, so put them in a file that only you can read, with `export` before each.
- It does not run `git pull`. For clones that nobody works in, put that before it.
- A sync that begins while another one is running ends at once.
- What is in the index but not in the file stays, and `sync` says so. An empty folder is an error, as it is mostly a drive that is not connected.

### What belongs together

Issues, pull requests, pages, threads in Slack, commits, documents and code name each other: by a key such as `PAY-12`, by a number such as `#12`, or by a link. `about` follows these names in both directions, whatever the source:

```console
$ crossripple about PAY-12
PAY-12 Refunds fail twice (Done)
  jira/PAY/issues/PAY-12.md:1

It names:
  confluence/ENG/pages/11.md:1  Refund policy

It is named by:
  acme/orders/pulls/7.md:1  acme/orders#7 Retry refunds (Merged 2026-01-05)
    changes api/refund.go
  orders/api/refund.go:3  giveBack
```

- It takes a key, `acme/orders#7`, the address of an issue or a page, or the place of any file, such as `handbook/refunds.docx`.
- `impact` shows the issues and pages behind each pull request, so the way from a function to the reason for it is one step.
- The name of the branch counts too, as in `fix/pay-12-retry`. GitHub gives it only with a token.
- A name that only looks like a key is not shown, unless you ask for it. The short links of Confluence (`/wiki/x/…`) are not followed.

### For coding agents

```sh
claude mcp add crossripple -- /path/to/crossripple mcp
```

Any other MCP client can start `crossripple mcp` too, or connect to `/mcp` of the server. The tools are `impact`, `about`, `contract`, `search`, `find_symbol`, `read_file`, `service_map`, `lost_calls` and `list_repos`. All of them only read.

### Search by meaning

Without anything else, search compares words. With an embedding model it also compares meaning. Any server with the OpenAI protocol works, such as [Ollama](https://ollama.com) on your computer:

```sh
ollama pull nomic-embed-text
export EMBED_MODEL=nomic-embed-text     # EMBED_URL is Ollama if you do not set it
./bin/crossripple index ~/code/orders
```

To keep a laptop cool while a large repository is read for the first time, set `EMBED_PAUSE=3s`: the model then rests after every 32 pieces.

Your code and your documents go to the server in `EMBED_URL`, and nowhere else. If it does not answer, search goes on with words.

For 40 questions in everyday words, the right code was the first result 17 times with a model and 9 times without, and among the first ten 30 and 23 times.

## What it reads

| | |
|---|---|
| Languages | Java, C#, Python, Go, JavaScript, TypeScript, and the scripts in Vue and Svelte files |
| Servers | Spring (also with the endpoints at an interface in the same repository), ASP.NET, NestJS, Express, Fastify, Next.js, Flask, FastAPI, Go `net/http`, chi, gin, echo and similar |
| Clients | fetch, axios, Angular, requests, httpx, Go `net/http`, RestTemplate, WebClient, Feign (also with the client in a library of the same repository), OkHttp, HttpClient (also with the address in `appsettings.json`), and some generated clients (Kiota, OpenAPI for TypeScript) |
| Messages | Kafka in all six languages; RabbitMQ, JMS and SQS with Spring; Spring Cloud Stream, with the topics in YAML or `.properties`; by the name of the topic or queue |
| gRPC | clients and servers in all six languages |
| Dubbo | services and references with annotations in Java; by the name of the interface |
| Gateways | nginx, Kong, Spring Cloud Gateway and Zuul, with routes in YAML or `.properties`, or in Java with `RouteLocatorBuilder`; also in the files of Spring Cloud Config; without written routes, the programs of the same repository that the gateway can find in a registry; YARP and Ocelot, with routes in JSON, also to `localhost` if `launchSettings.json` has the port |
| .NET Aspire | the programs in the code of the host, and which of them get the address of another one with `WithReference` or `WithEnvironment` |
| Also | OpenAPI and `.proto` files |
| Documents | PDF, Word, PowerPoint, Excel, mail, Markdown, and HTML and CSV outside of git |
| git | messages of commits |
| GitHub | issues and pull requests, with their comments |
| Jira, Confluence, Notion | issues, pages and blog posts, with their comments |
| Google Drive | Docs, Sheets, Slides and other documents |
| Slack | threads and other messages of a channel |

## How it works

1. **Read.** tree-sitter parses each file. Nothing is built or run. crossripple works out the texts that the code puts together: `BASE + "/orders/" + id` becomes `{}/orders/{}`, also with constants from other files and with defaults of settings.
2. **Extract.** [Rules](docs/rules.md) say what an endpoint, a call or a topic looks like in each library.
3. **Match.** Only when a question comes are uses and providers joined, so repositories can be indexed in any order. An address that names the service counts more than a path that only looks the same. If several services fit, all are shown, with less certainty.
4. **Follow.** Calls inside a repository are joined by name and receiver. This has no type information, so a common name such as `get` is not followed if it is unclear.

Everything is in one Postgres database, in its own schema.

## Access

Without tokens, the server only listens on your computer. To share it, give each team a token that opens some repositories:

```yaml
# tokens.yaml, for a token from: openssl rand -hex 32
# and its hash from: printf %s "$TOKEN" | shasum -a 256
- name: web team
  sha256: <the 64 characters that shasum prints>
  repos: [web, orders]      # or ["*"]
```

```sh
TOKENS_FILE=tokens.yaml ADDR=0.0.0.0:8080 ./bin/crossripple serve
```

What a token does not open is left out of every answer, also of the map and of the impact. Put a proxy with TLS in front. `crossripple mcp` and the command line use the database directly and see everything.

## Limits

- It reads files, git, GitHub, Jira, Confluence, Notion, Google Drive and Slack. It does not connect to Microsoft Teams or SharePoint; what they export as files can be indexed.
- It reads code, and does not run it. Addresses that exist only in a configuration service or in a cluster are not seen.
- It does not read Ruby, PHP, Rust, Kotlin or C++ yet.
- Two services with the same gRPC service name are told apart only by their repository.
- Two Dubbo services with the same interface, but another group or version, are not told apart. Services in XML files are not read.
- In .NET, interfaces of Refit and messages with MassTransit or Azure Service Bus are not read yet. Addresses in `appsettings.json` count if the code of the repository uses their key for more than redirects or CORS.
- Routes of Spring Cloud Gateway that are written with `GatewayRouterFunctions` are not read.
- A topic whose name comes only from a setting is matched if the setting has a default, or if it is a `destination` of Spring Cloud Stream. Messages that Debezium makes from a table are not seen.
- Search compares all vectors, without an approximate index. That is exact, and was tried with about ten thousand pieces of code, not with millions.

## Work on it

```sh
make db test lint     # the tests need the database
make eval             # downloads the public projects and measures
```

[Apache 2.0](LICENSE)

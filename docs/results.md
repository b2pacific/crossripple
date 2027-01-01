# Results

Measured on 1 January 2027 with `make eval`, on 22 public projects at fixed commits.

## Links between services

For each project, the true links were written down from its deployment files, such as the addresses in `docker-compose.yml`, and not from the output of crossripple. They are in [eval/projects.yaml](../eval/projects.yaml), with the source of each.

| Project | Links between services | Found | On the first run | With languages that are not read | Not in the list |
|---|---|---|---|---|---|
| microservices-demo | 16 | 15 | was used while writing | 15 of 16 | 0 |
| spring-petclinic-microservices | 6 | 6 | was used while writing | 6 of 6 | 0 |
| opentelemetry-demo | 12 | 12 | 1 | 12 of 19 | 2 |
| retail-store-sample-app | 6 | 5 | 0 | 5 of 6 | 0 |
| piggymetrics | 9 | 7 | 4 | 7 of 9 | 0 |
| aks-store-demo | 4 | 3 | 2 | 3 of 9 | 1 |
| robot-shop | 11 | 10 | 8 | 10 of 13 | 5 |
| bank-of-anthos | 7 | 5 | 1 | 5 of 7 | 3 |
| microservice | 5 | 2 | 0 | 2 of 5 | 0 |
| eShop | 9 | 1 | this is it | 1 of 9 | 2 |
| sample-spring-microservices-new | 6 | 6 | 3 | 6 of 6 | 0 |
| microservice-app-example | 4 | 2 | this is it | 2 of 4 | 0 |
| spring-cloud-netflix-example | 2 | 2 | this is it | 2 of 2 | 0 |
| Springy-Store-Microservices | 14 | 8 | 0 | 8 of 14 | 0 |
| spring-cloud-microservice-example | 4 | 1 | this is it | 1 of 4 | 0 |
| spring-cloud-microservice-example-java | 2 | 2 | this is it | 2 of 2 | 0 |
| weshop | 9 | 8 | 1 | 8 of 9 | 3 |
| newbee-mall-cloud | 17 | 17 | 8 | 17 of 17 | 0 |
| simplemall | 8 | 4 | this is it | 4 of 8 | 0 |
| exchange | 25 | 23 | 7 | 23 of 25 | 0 |
| Mall | 4 | 4 | this is it | 4 of 4 | 0 |
| killbug | 18 | 16 | this is it | 16 of 18 | 6 |
| **All that led to changes** | 147 | 127 |  | 127 of 161 | 14 |
| **All that came last** | 51 | 32 |  | 32 of 51 | 8 |

**The number to trust is the last row: 32 of 51.** Nothing was changed because of what these eight projects showed. Six of them were added later, each time when something was improved for others, and their links were written down before they were measured.

The other projects were used to improve crossripple. Twelve of them were new when they were measured for the first time, and the column "On the first run" says what was found then: 35 of 125 together. The mistakes they showed were corrected, and most of the corrections are general: constants from other files, Vue files, generated clients, nginx, addresses that a small function builds, routes that a config server has, names in a registry, endpoints at interfaces and Feign clients in a shared library, routes in `.properties` files, calls with Dubbo. That is why 127 of 147 is found now, and why this number says little about your code.

What was missed, and what was found although it is not in the list:

- microservices-demo, missed: frontend → shoppingassistantservice
- opentelemetry-demo, not in the list: load-generator → agent, opentelemetry-demo → frontend
- retail-store-sample-app, missed: load-generator → ui
- piggymetrics, missed: notification-service → auth-service, statistics-service → auth-service
- aks-store-demo, missed: makeline-service → order-service
- aks-store-demo, not in the list: store-admin → ai-service
- robot-shop, missed: dispatch → payment
- robot-shop, not in the list: load-gen → cart, load-gen → catalogue, load-gen → payment, load-gen → shipping, load-gen → user
- bank-of-anthos, missed: frontend → ledgerwriter, frontend → userservice
- bank-of-anthos, not in the list: frontend → ledgermonolith, ledgerwriter → ledgermonolith, loadgenerator → userservice
- microservice, missed: microservice-demo-zuul-server → microservice-demo-catalog, microservice-demo-zuul-server → microservice-demo-customer, microservice-demo-zuul-server → microservice-demo-order
- eShop, missed: Basket.API → Identity.API, Ordering.API → Identity.API, WebApp → Basket.API, WebApp → Catalog.API, WebApp → Identity.API, WebApp → Ordering.API, WebhookClient → Identity.API, Webhooks.API → Identity.API
- eShop, not in the list: HybridApp → Catalog.API, WebAppComponents → Catalog.API
- microservice-app-example, missed: frontend → todos-api, log-message-processor → todos-api
- Springy-Store-Microservices, missed: edge-server → config-server, edge-server → eureka-server, product-service → store-service, recommendation-service → store-service, review-service → store-service, store-service → authorization-server
- spring-cloud-microservice-example, missed: api-gateway-microservice → movie-microservice, api-gateway-microservice → recommendation-microservice, api-gateway-microservice → users-microservice
- weshop, missed: weshop-user → weshop-wechat
- weshop, not in the list: weshop-admin-ui → weshop-admin, weshop-admin-ui → weshop-goods, weshop-admin-ui → weshop-user
- simplemall, missed: zuul-server → account-sevice, zuul-server → order-service, zuul-server → payment-service, zuul-server → product-service
- exchange, missed: ws-route → market, ws-route → ws
- killbug, missed: killbug-frontend → killbug-websocket, killbug-frontend → server
- killbug, not in the list: killbug-frontend → killbug-auth, killbug-frontend → killbug-bounty, killbug-frontend → killbug-chat, killbug-frontend → killbug-index, killbug-frontend → killbug-user, killbug-frontend → killbug_question

Why links are missed:

- **The address is only in a configuration.** In eShop, five of the eight missed links are logins through the identity service, which a library does from its settings. In `microservice` and `simplemall`, the gateway learns its routes from a registry while it runs.
- **Addresses and topics are put together from settings**, such as `${app.eureka.host}` and the `destination` of Spring Cloud Stream in `Springy-Store-Microservices` and `exchange`.
- **The routes are in another repository.** The gateway of `spring-cloud-microservice-example` gets them from there.
- **The path is put together in a way that was not worked out**, or goes through a wrapper. A [rule](rules.md) can help with the second.

Links that are "not in the list" are not all wrong. `load-gen → cart` in robot-shop is a real call that goes through the gateway, and the list has only the link to the gateway. The six of `killbug-frontend` are of the same kind. `frontend → ledgermonolith` is another way to run Bank of Anthos, where one program has the endpoints of three. `weshop-admin-ui → weshop-admin` is right too, but was left out when the list was written. The other two of `weshop-admin-ui` are wrong: it calls endpoints that `weshop-admin` does not have, and others have similar ones.

## Search

40 questions in everyday words, such as "does the sender have enough money for the transfer", written from the lists of files before the search was tried. All projects are in one index. They are in [eval/questions.yaml](../eval/questions.yaml).

| Search | First result is right | In the first 5 | In the first 10 | Mean time |
|---|---|---|---|---|
| words only | 10 of 40 | 16 of 40 | 23 of 40 | 17 ms |
| words and meaning (`nomic-embed-text`) | 17 of 40 | 27 of 40 | 30 of 40 | 441 ms |

These questions avoid the words of the code on purpose, which is hard for a search by words.

The second row was measured on 26 December 2026, with 12 projects. The model ran on a laptop with Ollama. The time of the second row includes turning the question into a vector.

## What this does not measure

- Whether every step inside a repository is right. Calls are joined by name, without types.
- Large companies. The projects have 3 to 20 services each, and most are examples made for teaching.
- The lists of true links and the questions were written by an AI model from the files of the projects. The authors of the projects did not check them.

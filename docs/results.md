# Results

Measured on 26 December 2026 with `make eval`, on 12 public projects at fixed commits.

## Links between services

For each project, the true links were written down from its deployment files, such as the addresses in `docker-compose.yml`, and not from the output of crossripple. They are in [eval/projects.yaml](../eval/projects.yaml), with the source of each.

| Project | Links between services | Found | On the first run | With languages that are not read | Not in the list |
|---|---|---|---|---|---|
| microservices-demo | 16 | 15 | was used while writing | 15 of 16 | 0 |
| spring-petclinic-microservices | 6 | 6 | was used while writing | 6 of 6 | 0 |
| opentelemetry-demo | 12 | 11 | 1 | 11 of 19 | 2 |
| retail-store-sample-app | 6 | 5 | 0 | 5 of 6 | 0 |
| piggymetrics | 9 | 6 | 4 | 6 of 9 | 0 |
| aks-store-demo | 4 | 3 | 2 | 3 of 9 | 1 |
| robot-shop | 11 | 10 | 8 | 10 of 13 | 5 |
| bank-of-anthos | 7 | 5 | 1 | 5 of 7 | 3 |
| microservice | 5 | 2 | 0 | 2 of 5 | 0 |
| eShop | 9 | 1 | this is it | 1 of 9 | 2 |
| sample-spring-microservices-new | 6 | 3 | this is it | 3 of 6 | 3 |
| microservice-app-example | 4 | 2 | this is it | 2 of 4 | 0 |
| **All that led to changes** | 76 | 63 |  | 63 of 90 | 11 |
| **All that came last** | 19 | 6 |  | 6 of 19 | 5 |

**The number to trust is the last row: 6 of 19.** These three projects were measured once, and nothing was changed afterwards.

The other projects were used to improve crossripple. Seven of them were new when they were measured for the first time, and the column "On the first run" says what was found then: 16 of 54 together. The mistakes they showed were corrected, and most of the corrections are general: constants from other files, Vue files, generated clients, nginx, addresses that a small function builds. That is why 63 of 76 is found now, and why this number says little about your code.

What was missed, and what was found although it is not in the list:

- microservices-demo, missed: frontend → shoppingassistantservice
- opentelemetry-demo, missed: accounting → checkout
- opentelemetry-demo, not in the list: load-generator → agent, opentelemetry-demo → frontend
- retail-store-sample-app, missed: load-generator → ui
- piggymetrics, missed: gateway → auth-service, notification-service → auth-service, statistics-service → auth-service
- aks-store-demo, missed: makeline-service → order-service
- aks-store-demo, not in the list: store-admin → ai-service
- robot-shop, missed: dispatch → payment
- robot-shop, not in the list: load-gen → cart, load-gen → catalogue, load-gen → payment, load-gen → shipping, load-gen → user
- bank-of-anthos, missed: frontend → ledgerwriter, frontend → userservice
- bank-of-anthos, not in the list: frontend → ledgermonolith, ledgerwriter → ledgermonolith, loadgenerator → userservice
- microservice, missed: microservice-demo-zuul-server → microservice-demo-catalog, microservice-demo-zuul-server → microservice-demo-customer, microservice-demo-zuul-server → microservice-demo-order
- eShop, missed: Basket.API → Identity.API, Ordering.API → Identity.API, WebApp → Basket.API, WebApp → Catalog.API, WebApp → Identity.API, WebApp → Ordering.API, WebhookClient → Identity.API, Webhooks.API → Identity.API
- eShop, not in the list: HybridApp → Catalog.API, WebAppComponents → Catalog.API
- sample-spring-microservices-new, missed: gateway-service → department-service, gateway-service → employee-service, gateway-service → organization-service
- sample-spring-microservices-new, not in the list: config-service → department-service, config-service → employee-service, config-service → organization-service
- microservice-app-example, missed: frontend → todos-api, log-message-processor → todos-api

Why links are missed:

- **The address is only in a configuration.** In eShop, five of the eight missed links are logins through the identity service, which a library does from its settings. In `microservice`, the gateway learns its routes from a registry while it runs.
- **The routes are in another place than the gateway.** `sample-spring-microservices-new` keeps the routes in `config-service`, so the three links are found, but from the wrong service. This counts as three missed and three extra.
- **The path is put together in a way that was not worked out**, or goes through a wrapper. A [rule](rules.md) can help with the second.

Links that are "not in the list" are not all wrong. `load-gen → cart` in robot-shop is a real call that goes through the gateway, and the list has only the link to the gateway. `frontend → ledgermonolith` is another way to run Bank of Anthos, where one program has the endpoints of three.

## Search

40 questions in everyday words, such as "does the sender have enough money for the transfer", written from the lists of files before the search was tried. All 12 projects are in one index. They are in [eval/questions.yaml](../eval/questions.yaml).

| Search | First result is right | In the first 5 | In the first 10 | Mean time |
|---|---|---|---|---|
| words only | 9 of 40 | 17 of 40 | 23 of 40 | 18 ms |
| words and meaning (`nomic-embed-text`) | 17 of 40 | 27 of 40 | 30 of 40 | 441 ms |

These questions avoid the words of the code on purpose, which is hard for a search by words.

The model ran on a laptop with Ollama. The time of the second row includes turning the question into a vector.

## What this does not measure

- Whether every step inside a repository is right. Calls are joined by name, without types.
- Large companies. The projects have 3 to 20 services each, and most are examples made for teaching.
- The lists of true links and the questions were written by an AI model from the files of the projects. The authors of the projects did not check them.

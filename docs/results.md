# Results

Measured on 2 January 2027 with `make eval`, on 54 public projects at fixed commits.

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
| microservice | 5 | 5 | 0 | 5 of 5 | 0 |
| eShop | 9 | 9 | 1 | 9 of 9 | 2 |
| sample-spring-microservices-new | 6 | 6 | 3 | 6 of 6 | 0 |
| microservice-app-example | 4 | 2 | this is it | 2 of 4 | 0 |
| spring-cloud-netflix-example | 2 | 2 | this is it | 2 of 2 | 0 |
| Springy-Store-Microservices | 14 | 11 | 0 | 11 of 14 | 0 |
| spring-cloud-microservice-example | 4 | 1 | 1 | 1 of 4 | 0 |
| spring-cloud-microservice-example-java | 2 | 2 | this is it | 2 of 2 | 0 |
| weshop | 9 | 8 | 1 | 8 of 9 | 11 |
| newbee-mall-cloud | 17 | 17 | 8 | 17 of 17 | 0 |
| simplemall | 8 | 8 | 4 | 8 of 8 | 2 |
| exchange | 25 | 25 | 7 | 25 of 25 | 0 |
| Mall | 4 | 4 | this is it | 4 of 4 | 0 |
| killbug | 18 | 16 | this is it | 16 of 18 | 6 |
| saga-pattern-microservices | 7 | 3 | 3 | 3 of 7 | 0 |
| spring-cloud-stream-demo | 1 | 1 | 0 | 1 of 1 | 0 |
| sample-message-driven-microservices | 4 | 4 | 4 | 4 of 4 | 0 |
| sample-spring-cloud-stream | 4 | 4 | this is it | 4 of 4 | 0 |
| spring-cloud-stream-microservice-communication | 4 | 4 | this is it | 4 of 4 | 0 |
| event-stream-processing-microservices | 21 | 14 | 14 | 14 of 21 | 0 |
| e-commerce-microservice | 2 | 2 | this is it | 2 of 2 | 0 |
| spring-cloud-yes | 3 | 3 | 2 | 3 of 3 | 1 |
| sample-spring-hystrix | 3 | 3 | this is it | 3 of 3 | 0 |
| xbin-store-cloud | 26 | 24 | this is it | 24 of 26 | 3 |
| myfeed | 4 | 4 | this is it | 4 of 4 | 4 |
| e-commerce-microservices | 8 | 8 | this is it | 8 of 8 | 0 |
| microservices | 3 | 3 | 2 | 3 of 3 | 0 |
| spring-cloud-demo | 4 | 4 | this is it | 4 of 4 | 0 |
| ecommerce-microservices-spring-reactive-webflux | 3 | 3 | this is it | 3 of 3 | 0 |
| spring-microservices | 5 | 5 | this is it | 5 of 5 | 0 |
| sample-spring-microservices-with-webflux | 5 | 5 | this is it | 5 of 5 | 0 |
| eshop-distributed | 3 | 3 | this is it | 3 of 3 | 0 |
| run-aspnetcore-microservices | 6 | 4 | 1 | 4 of 6 | 0 |
| S04E03---.NET-Microservices-Course- | 2 | 2 | 1 | 2 of 2 | 0 |
| WoodgroveBank | 2 | 2 | this is it | 2 of 2 | 0 |
| ski-resort-demo | 30 | 29 | this is it | 29 of 30 | 1 |
| simple-transaction | 3 | 3 | 0 | 3 of 3 | 2 |
| AspNetCore-Api-Gateway-Demo | 3 | 3 | this is it | 3 of 3 | 0 |
| DemoMicroserviceSolution | 4 | 4 | this is it | 4 of 4 | 0 |
| ecommerce-microservices | 12 | 12 | 11 | 12 of 12 | 0 |
| BankAPI | 3 | 3 | 2 | 3 of 3 | 1 |
| yarp-api-gateway-sample | 2 | 2 | this is it | 2 of 2 | 0 |
| sd4261_msa-handson | 4 | 4 | 3 | 4 of 4 | 0 |
| Mango_Microservices | 16 | 12 | this is it | 12 of 16 | 0 |
| dev-store | 15 | 9 | 1 | 9 of 15 | 3 |
| booking-microservices | 9 | 9 | 5 | 9 of 9 | 5 |
| **All that led to changes** | 261 | 227 |  | 227 of 275 | 38 |
| **All that came last** | 158 | 147 |  | 147 of 158 | 14 |

**The number to trust is the last row: 147 of 158.** Nothing was changed because of what these twenty-three projects showed. Most of them were added later, each time when something was improved for others, and their links were written down before they were measured. They are of these kinds:

- Fifteen use what had just been added or corrected: two have Spring Cloud Stream (8 of 8), three have a gateway without written routes (29 of 31), two have Feign clients (12 of 12), four have routes in Java or below `gateway.mvc` (17 of 17), three have a gateway with YARP or Ocelot (9 of 9), and one has its addresses in `appsettings.json` (12 of 16).
- Three have .NET Aspire. They are at 34 of 35, and that says little: their links were written down from `WithReference` in the host, which crossripple reads too. `ski-resort-demo` alone has 30 of them.
- The other five are at 26 of 30.

A project leaves this row when it leads to a change, so the row keeps the ones that went well. What a new project can be like is better seen at the last three that were added, for addresses in `appsettings.json`: **18 of 40 on the first run**. `dev-store` was at 1 of 15, as many of its files are in UTF-16, which was not read, and `booking-microservices` at 5 of 9, as its settings for YARP have another name. Both were corrected.

One link of `sd4261_msa-handson` was taken out of the list after the measurement. It came from a message that is sent only in a comment.

The other projects were used to improve crossripple. Twenty-nine of them were new when they were measured for the first time, and the column "On the first run" says what was found then: 90 of 239 together. The mistakes they showed were corrected, and most of the corrections are general: constants from other files, Vue files, generated clients, nginx, addresses that a small function builds, routes that a config server has, names in a registry, endpoints at interfaces and Feign clients in a shared library, routes in `.properties` files, calls with Dubbo, topics in the settings of Spring Cloud Stream, gateways that find services in a registry, the host of .NET Aspire, gateways with YARP and Ocelot, addresses in `appsettings.json`, files in UTF-16. That is why 227 of 261 is found now, and why this number says little about your code.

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
- eShop, not in the list: HybridApp → Catalog.API, WebAppComponents → Catalog.API
- microservice-app-example, missed: frontend → todos-api, log-message-processor → todos-api
- Springy-Store-Microservices, missed: edge-server → config-server, edge-server → eureka-server, store-service → authorization-server
- spring-cloud-microservice-example, missed: api-gateway-microservice → movie-microservice, api-gateway-microservice → recommendation-microservice, api-gateway-microservice → users-microservice
- weshop, missed: weshop-user → weshop-wechat
- weshop, not in the list: weshop-admin-ui → weshop-admin, weshop-admin-ui → weshop-goods, weshop-admin-ui → weshop-user, weshop-api-gateway → weshop-example-consumer, weshop-api-gateway → weshop-example-provider, weshop-api-gateway → weshop-goods, weshop-api-gateway → weshop-order, weshop-api-gateway → weshop-pay, weshop-api-gateway → weshop-storage, weshop-api-gateway → weshop-user, weshop-api-gateway → weshop-wechat
- simplemall, not in the list: zuul-server → front-app, zuul-server → msg-service
- killbug, missed: killbug-frontend → killbug-websocket, killbug-frontend → server
- killbug, not in the list: killbug-frontend → killbug-auth, killbug-frontend → killbug-bounty, killbug-frontend → killbug-chat, killbug-frontend → killbug-index, killbug-frontend → killbug-user, killbug-frontend → killbug_question
- saga-pattern-microservices, missed: customer-service → order-service, inventory-service → order-service, order-service → customer-service, order-service → inventory-service
- event-stream-processing-microservices, missed: account-web → account-worker, order-web → order-worker, order-worker → payment-web, order-worker → warehouse-web, payment-web → payment-worker, warehouse-web → warehouse-worker, warehouse-worker → order-web
- spring-cloud-yes, not in the list: zuul-server → hystrix-dashboard
- xbin-store-cloud, missed: xbin-store-cloud-web-portal → xbin-store-cloud-service-portal, xbin-store-cloud-zuul → xbin-store-cloud-web-portal
- xbin-store-cloud, not in the list: xbin-store-cloud-web-item → xbin-store-cloud-service-search, xbin-store-cloud-web-item → xbin-store-cloud-web-search, xbin-store-cloud-web-portal → xbin-store-cloud-web-search
- myfeed, not in the list: myfeed-router → myfeed-admin, myfeed-router → myfeed-feed, myfeed-router → myfeed-ui, myfeed-router → myfeed-user
- run-aspnetcore-microservices, missed: Ordering.API → Basket.API, Shopping.Web → YarpApiGateway
- ski-resort-demo, missed: AlpineAI.App → frontend
- ski-resort-demo, not in the list: frontend → responses-gateway
- simple-transaction, not in the list: Console → Identity, Console → src/Services/Transaction
- BankAPI, not in the list: UserActivity.Application → WebAPI.Presentation
- Mango_Microservices, missed: Mango.Services.EmailAPI → Mango.Services.AuthAPI, Mango.Services.EmailAPI → Mango.Services.OrderAPI, Mango.Services.EmailAPI → Mango.Services.ShoppingCartAPI, Mango.Services.RewardAPI → Mango.Services.OrderAPI
- dev-store, missed: DevStore.Bff.Checkout → DevStore.Identity.API, DevStore.Billing.API → DevStore.Identity.API, DevStore.Catalog.API → DevStore.Identity.API, DevStore.Customers.API → DevStore.Identity.API, DevStore.Orders.API → DevStore.Identity.API, DevStore.ShoppingCart.API → DevStore.Identity.API
- dev-store, not in the list: DevStore.Bff.Checkout → DevStore.WebApp.MVC, DevStore.Identity.API → DevStore.WebApp.MVC, DevStore.WebApp.MVC → DevStore.Orders.API
- booking-microservices, not in the list: Booking.Api → src/Services/Identity/src/Identity, Flight.Api → src/Services/Identity/src/Identity, Passenger.Api → src/Services/Identity/src/Identity, src/Services/Booking/src/Booking → src/Services/Flight/src/Flight, src/Services/Booking/src/Booking → src/Services/Passenger/src/Passenger

Why links are missed:

- **The address is only in a configuration**, and a library uses it, such as for logins in `piggymetrics`.
- **Some of .NET is not read yet**: interfaces of Refit and messages with MassTransit (`run-aspnetcore-microservices`), queues of Azure Service Bus (`Mango_Microservices`), and addresses that only a package from outside uses, such as the one for logins in `dev-store`.
- **One program is made of more projects.** In `booking-microservices` and `BankAPI`, links are found, but some of them also or only between the libraries of the programs.
- **Addresses and topics are put together from settings**, such as `${app.eureka.host}` in `Springy-Store-Microservices`.
- **The code does not say who writes.** In `saga-pattern-microservices`, programs write to a table, and Debezium makes messages from it. In `event-stream-processing-microservices`, the workers follow links that are in the messages.
- **The routes are in another repository.** The gateway of `spring-cloud-microservice-example` gets them from there.
- **The path is put together in a way that was not worked out**, or goes through a wrapper. A [rule](rules.md) can help with the second.

Links that are "not in the list" are not all wrong. `load-gen → cart` in robot-shop is a real call that goes through the gateway, and the list has only the link to the gateway. The six of `killbug-frontend` and the two of `Console` in `simple-transaction` are of the same kind. `frontend → ledgermonolith` is another way to run Bank of Anthos, where one program has the endpoints of three. `weshop-admin-ui → weshop-admin` is right too, but was left out when the list was written. The links of `weshop-api-gateway`, two of `zuul-server` in `simplemall`, and those of `myfeed-router` go to programs that the gateway finds in the registry. It can send requests there, but nobody may do so, and these links are marked as half sure. `HybridApp` and `WebAppComponents` in eShop do call the catalog, the first one through a gateway. `frontend → responses-gateway` in `ski-resort-demo` is right too: when the project is published, the gateway serves the frontend and gets its calls. Those of `booking-microservices` and `BankAPI` are between libraries of the right programs. Two of `dev-store` are wrong, as more programs have the same path; they are marked as half sure. The other two of `weshop-admin-ui` are wrong: it calls endpoints that `weshop-admin` does not have, and others have similar ones.

## Search

40 questions in everyday words, such as "does the sender have enough money for the transfer", written from the lists of files before the search was tried. All projects are in one index. They are in [eval/questions.yaml](../eval/questions.yaml).

| Search | First result is right | In the first 5 | In the first 10 | Mean time |
|---|---|---|---|---|
| words only | 7 of 40 | 16 of 40 | 18 of 40 | 54 ms |
| words and meaning (`nomic-embed-text`) | 17 of 40 | 27 of 40 | 30 of 40 | 441 ms |

These questions avoid the words of the code on purpose, which is hard for a search by words.

The second row was measured on 26 December 2026, with 12 projects. The model ran on a laptop with Ollama. The time of the second row includes turning the question into a vector.

## What this does not measure

- Whether every step inside a repository is right. Calls are joined by name, without types.
- Large companies. The projects have 3 to 20 services each, and most are examples made for teaching.
- The lists of true links and the questions were written by an AI model from the files of the projects. The authors of the projects did not check them.

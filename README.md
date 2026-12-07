# TrackerBit Gin API

<!-- markdownlint-disable MD033 -->

<div align="center">
  <img src=".github/satellite-logo.png" alt="Satellite Logo" width="130">
  <h1><b>TrackerBit Gin API</b></h1>
  <p>Gin API to monitor the availability of websites, domains, subdomains and APIs.</p>
  <p>
    <img src="https://img.shields.io/github/last-commit/id0ubl3g/tracker-bit-gin-api?style=flat&logo=git&logoColor=white&color=0080ff" alt="Last Commit">
    <img src="https://img.shields.io/github/languages/top/id0ubl3g/tracker-bit-gin-api?style=flat&color=0080ff" alt="Top Language">
    <img src="https://img.shields.io/github/languages/count/id0ubl3g/tracker-bit-gin-api?style=flat&color=0080ff" alt="Languages Count">
  </p>
</div>

<!-- markdownlint-enable MD033 -->

## Table of Contents

- [Overview](#overview)
- [Features](#features)
- [Project Structure](#project-structure)
- [Prerequisites](#prerequisites)
- [Manual Installation (Ubuntu/Debian)](#manual-installation-ubuntudebian)
- [Environment Configuration](#environment-configuration)
- [Running the Application](#running-the-application)
- [API Documentation](#api-documentation)
  - [Endpoints](#endpoints)
  - [Response Format](#response-format)
  - [Core Endpoints](#core-endpoints)
    - [Create Monitor Endpoint](#create-monitor-endpoint)
    - [Get Monitor Endpoint](#get-monitor-endpoint)
    - [Delete Monitor Endpoint](#delete-monitor-endpoint)
    - [Check History Endpoint](#check-history-endpoint)
    - [Incidents Endpoint](#incidents-endpoint)
  - [Example Use Case](#example-use-case)
    - [From Registration to Deletion](#from-registration-to-deletion)
- [Monitor Status](#monitor-status)
  - [Slow limit](#slow-limit)
- [Mocks](#mocks)
- [Pauses](#pauses)
- [Providers](#providers)
- [Maintenance](#maintenance)
- [Incidents](#incidents)
- [Roadmap](#roadmap)
- [License](#license)

## Overview

The TrackerBit Gin API is the backend of TrackerBit, a platform to monitor the availability of websites, domains, subdomains and APIs. It is developed in Go with Gin and stores the registered monitors in MongoDB. Redis already runs alongside it and is reserved for the dispatcher, the check queues, the locks and the coordination of the workers.

This is the first stage of the project: the monitors can be registered, listed, read and deleted, each monitor is checked when it is registered and then periodically by a scheduler inside the API (every minute by default). Every check updates the monitor status and is stored in the check history. The dispatcher and the workers coordinated through Redis come in a later stage.

## Features

- REST API with Gin and standardized JSON responses for success and errors
- Monitors stored in the `monitors` collection of MongoDB with the official Go driver
- Collection and indexes created automatically on startup
- Availability check when a monitor is registered and periodically after that (`CHECK_INTERVAL`, one minute by default, up to 10 monitors checked at the same time), with response time, HTTP status code and the reason of the failure
- Websites can be registered without `http://` or `https://`: HTTPS is tried first and HTTP is used when the site has no SSL, keeping it monitored with a warning
- A site whose TLS certificate is invalid, expired or issued for another domain, but that still answers, stays `online` with an invalid certificate warning instead of going offline
- Every check stored in the `checks` collection for 6 months, with a history endpoint by period (1h to 6 months) for the dashboard charts
- Incidents recorded in the `incidents` collection as they happen: one opens when a monitor stops being `online` and closes when it recovers, with an endpoint by period, monitor and state
- Three monitor types: `http` for websites, `api` for endpoints and `dns` for domains and subdomains, detected automatically from the response when the type is not chosen
- Validation per field with `422` responses that name each invalid field
- Unique identifiers (`monitor_<ObjectID>`) and UTC timestamps
- Health check that reports the MongoDB connection
- CORS configured through environment variables
- Graceful shutdown on `SIGINT` and `SIGTERM`
- API, MongoDB and Redis in Docker Compose with persistent volumes, health checks and automatic restart

## Project Structure

```plaintext
└── tracker-bit-gin-api/
  ├── .github/
  │   └── satellite-logo.png
  ├── cmd/
  │   ├── mockserver/
  │   │   └── main.go
  │   └── seed/
  │       └── main.go
  ├── config/
  │   ├── config.go
  │   └── mongo.go
  ├── handlers/
  │   ├── check_handler.go
  │   ├── health_handler.go
  │   ├── incident_handler.go
  │   ├── maintenance_handler.go
  │   ├── monitor_handler.go
  │   └── response.go
  ├── models/
  │   ├── check.go
  │   ├── incident.go
  │   ├── maintenance.go
  │   ├── monitor.go
  │   ├── pause.go
  │   └── slow_limit_test.go
  ├── routes/
  │   └── routes.go
  ├── services/
  │   ├── check_service.go
  │   ├── checker.go
  │   ├── confirm_slow_test.go
  │   ├── connectivity.go
  │   ├── incident_service.go
  │   ├── maintenance_service.go
  │   ├── monitor_service.go
  │   ├── pause_service.go
  │   ├── probes.go
  │   ├── provider.go
  │   ├── scheduler.go
  │   └── schema.go
  ├── .dockerignore
  ├── .env.example
  ├── .gitignore
  ├── docker-compose.yml
  ├── Dockerfile
  ├── go.mod
  ├── go.sum
  ├── LICENSE
  ├── main.go
  ├── makefile
  └── README.md
```

The dashboard is developed in React, TypeScript and Vite in its own repository, [TrackerBit React](https://github.com/id0ubl3g/tracker-bit-react), cloned into the `frontend/` folder, which is kept out of this repository by `.gitignore`.

## Prerequisites

To run the TrackerBit Gin API, use Ubuntu 22.04, 24.04 or 26.04 (or a similar Debian-based system). The environment must include Docker and Docker Compose for the API, MongoDB and Redis containers, and `make` and `lsof` for the project commands. Go 1.26 or higher is only needed to run the API outside Docker with `make api`. Node.js 20 or higher is only needed to run the frontend.

## Manual Installation (Ubuntu/Debian)

Update system & install base dependencies

```sh
sudo apt update && sudo apt upgrade -y
sudo apt install -y git make lsof curl
```

### Install Go

Only needed for `make api`. Install Go from the official release, since the version in the Ubuntu repositories may be older than 1.26:

```sh
curl -fsSL -o /tmp/go.tar.gz "https://go.dev/dl/$(curl -fsSL 'https://go.dev/VERSION?m=text' | head -1).linux-amd64.tar.gz"
sudo rm -rf /usr/local/go && sudo tar -C /usr/local -xzf /tmp/go.tar.gz
echo 'export PATH=$PATH:/usr/local/go/bin' >> ~/.profile && source ~/.profile
go version
```

For other systems, follow the official guide: [https://go.dev/doc/install](https://go.dev/doc/install)

### Install Docker

Install Docker and Docker Compose from the Ubuntu repositories:

```sh
sudo apt install -y docker.io docker-compose-v2
sudo systemctl enable --now docker
sudo usermod -aG docker $USER
```

Log out and log back in so Docker can be used without `sudo`. For other systems, follow the official guide: [https://docs.docker.com/engine/install/](https://docs.docker.com/engine/install/)

## Environment Configuration

Configure environment variables

```sh
cp .env.example .env
```

`make run` creates the `.env` from `.env.example` when it does not exist. Configure the environment variables in `.env`:

| Variable | Description |
| -------- | ----------- |
| `APP_PORT` | Port of the API, `8080` by default |
| `GIN_MODE` | Gin mode, `debug` or `release` |
| `CORS_ALLOWED_ORIGINS` | Comma-separated origins allowed to call the API, `http://localhost:5173` by default |
| `CHECK_INTERVAL` | Interval between the periodic checks as a Go duration (`30s`, `1m`, `5m`), `1m` by default and at least `10s`. `off` turns the periodic checks off |
| `CONNECTIVITY_CHECK_HOSTS` | Comma-separated reference hosts used to confirm the server itself is online, `cloudflare.com,google.com,amazon.com` by default. `off` turns this confirmation off |
| `MONGODB_URI` | MongoDB connection used by `make api`, `mongodb://localhost:27017` by default |
| `MONGODB_DATABASE` | Database name, `trackerbit` by default |
| `REDIS_URL` | Redis connection used by `make api`, reserved for the dispatcher and the queues |
| `MONGODB_PORT` | Host port of the MongoDB container, `27017` by default |
| `REDIS_PORT` | Host port of the Redis container, `6379` by default |

When ports `27017` or `6379` are already used by another project, change `MONGODB_PORT` and `REDIS_PORT` and point `MONGODB_URI` and `REDIS_URL` to the new ports.

The frontend reads the API URL from `VITE_API_URL` in `frontend/.env`, `http://localhost:8080` by default.

Sensitive credentials should not be committed to the repository.

## Running the Application

```sh
git clone https://github.com/id0ubl3g/tracker-bit-gin-api
cd tracker-bit-gin-api
make run
```

The `make run` command builds the API image and starts every service in Docker: MongoDB, Redis and the Gin API on `http://localhost:8080`. Inside Docker the API reaches MongoDB and Redis by their service names, so `MONGODB_URI` and `REDIS_URL` in `.env` are only used by `make api`. On startup the API creates the `monitors` and `checks` collections and their indexes in the `trackerbit` database when they do not exist. Containers restart automatically, and the data is kept in the `trackerbit_mongodb_data` and `trackerbit_redis_data` volumes, so restarting the containers or the API does not lose any monitor.

| Command | Description |
| ------- | ----------- |
| `make run` | Build the API image and start the API, MongoDB and Redis containers |
| `make stop` | Stop all containers, keeping the data in the volumes |
| `make restart` | Rebuild and restart only the API container |
| `make logs` | Follow the API logs |
| `make api` | Run the API locally with `go run`, starting only MongoDB and Redis in Docker |
| `make databases` | Start only the MongoDB and Redis containers |
| `make build` | Build the `trackerbit-api` binary |
| `make check` | Check the formatting with `gofmt` and run `go vet` |
| `make mongo-shell` | Open `mongosh` on the database |
| `make kill-server` | Kill the local process listening on `APP_PORT` |
| `make frontend` | Install and start the frontend dev server from `frontend/` on `http://localhost:5173` |
| `make web-build` | Build the frontend for production |

To erase every monitor and start from an empty database, run `docker compose down -v`.

## API Documentation

### Endpoints

| Method   | Endpoint             | Description                                          |
| -------- | -------------------- | ---------------------------------------------------- |
| `GET`    | `/api/health`        | Returns the API health status and the MongoDB connection. |
| `GET`    | `/api/monitors`      | Lists the monitors in the saved order.               |
| `POST`   | `/api/monitors`      | Creates a monitor.                                   |
| `PUT`    | `/api/monitors/order` | Saves the order of the monitors.                    |
| `GET`    | `/api/monitors/<id>` | Returns a monitor.                                   |
| `PATCH`  | `/api/monitors/<id>` | Edits the name, URL, type, color or slow limit of a monitor. |
| `DELETE` | `/api/monitors/<id>` | Deletes a monitor and its checks.                    |
| `GET`    | `/api/checks`        | Lists the checks of a period, optionally of one monitor. |
| `GET`    | `/api/incidents`     | Lists the incidents of a period, optionally of one monitor or state. |
| `GET`    | `/api/maintenances`  | Lists maintenance windows, optionally by `state` (`scheduled`, `active`, `finished`) and `monitor_id`. |
| `POST`   | `/api/maintenances`  | Starts or schedules a maintenance window. |
| `POST`   | `/api/maintenances/<id>/end` | Ends an active window now, or cancels a scheduled one. |

Authentication is not implemented yet, so every endpoint is public.

### Response Format

Successful responses wrap the result in `data`:

```json
{
  "data": {
    "id": "monitor_6b10468907e709647062d2fd",
    "name": "Cloudly Game",
    "url": "https://cloudlygame.com.br",
    "type": "http",
    "status": "online",
    "response_time": 82,
    "has_ssl": true,
    "status_code": 200,
    "last_checked": "2026-12-02T12:00:00.082Z",
    "created_at": "2026-12-02T12:00:00Z"
  }
}
```

Errors return a code, a message and, for validation errors, the message of each invalid field:

```json
{
  "error": {
    "code": "validation_error",
    "message": "Verifique os campos informados.",
    "details": {
      "url": "Informe uma URL válida iniciando com http:// ou https://."
    }
  }
}
```

| Status | Code | When |
| ------ | ---- | ---- |
| `400` | `invalid_body` | The body is not valid JSON |
| `404` | `not_found` | The monitor does not exist |
| `404` | `route_not_found` | The route does not exist |
| `422` | `validation_error` | One or more fields are invalid |
| `503` | — | `GET /api/health` when MongoDB is unreachable |
| `504` | `timeout` | MongoDB took too long to answer |

### Core Endpoints

#### Create Monitor Endpoint

- **URL**: `/api/monitors`
- **Method**: `POST`
- **Description**: Checks the target and creates the monitor with the result, see [Monitor Status](#monitor-status). The check takes up to 10 seconds, and the monitor is created even when the target is offline. Returns `201`.

##### Request Body Create Monitor:

- **Content-Type**: `application/json`
- **Request Fields**:
  - `name`: Monitor name (required).
    - Type: `String`, up to 100 characters
    - **Example**: `Cloudly Game`
  - `url`: Target of the monitor (required).
    - Type: `String`, up to 2048 characters. For `http` and `api`, a URL with `http://` or `https://`, or only the address, such as `cloudlygame.com.br` or `api.cloudlygame.com.br/health`. Without the scheme, the API tries `https://` and falls back to `http://` when HTTPS does not answer or only answers with an invalid certificate, saving the URL that worked. For `dns`, only the hostname is stored, so `https://App.Example.com/path` is saved as `app.example.com`
    - **Example**: `cloudlygame.com.br`
  - `type`: Monitor type (optional, `auto` by default), shown on the dashboard as **Site**, **API**, **DNS**, **Ping** or **Porta**. With `auto`, a response with a JSON or XML `Content-Type` becomes `api` and any other response, or no response, becomes `http`. `dns` is never detected automatically, so a website that is down is not monitored as a domain that resolves.
    - Type: `String`, `auto`, `http`, `api`, `dns`, `ping` or `port`. For `ping`, `url` is a hostname or IPv4 address. For `port`, it is `host:port`, such as `db.example.com:5432`
    - **Example**: `http`
  - `metric`: Main number of an `http` or `api` monitor (optional, `server` by default): its `response_time`, the time on the charts and the one compared with `slow_after_ms`. Ignored for the other types.
    - Type: `String`, `server` (from the request sent to the first byte of the answer, what a visitor feels browsing the site) or `latency` (the TCP connection time, the network latency, like a ping). The API also accepts `first_visit` (the whole request from scratch: DNS, connection, TLS and server), which the dashboard does not offer
    - **Example**: `server`
  - `color`: Color of the monitor in the dashboard charts (optional). Empty means automatic: the first monitors without a color get blue, aqua, violet and magenta, in registration order, and the next ones get gray.
    - Type: `String`, `#RRGGBB`
    - **Example**: `#338ced`
  - `slow_after_ms`: Response time in milliseconds above which the monitor is `degraded` (optional). `0` or omitted uses the limit drawn from the history of the monitor, see [Slow limit](#slow-limit). Ignored for `dns`.
    - Type: `Integer`, from `100` to `9999`
    - **Example**: `1000`

###### Example Request Create Monitor

```sh
curl -X POST "http://127.0.0.1:8080/api/monitors" \
-H "Content-Type: application/json" \
-d '{"name": "Cloudly Game", "url": "cloudlygame.com.br"}'
```

#### Update Monitor Endpoint

- **URL**: `/api/monitors/<id>`
- **Method**: `PATCH`
- **Description**: Edits a monitor. Send only the fields that change, with the same rules as the creation. When `url` or `type` changes, the monitor is checked again right away and the check is stored in the history; changing only `name`, `color` or `slow_after_ms` does not check it, and a new `slow_after_ms` applies from the next check. Send `"color": ""` to go back to the automatic color and `"slow_after_ms": 0` to go back to the limit drawn from the history. Returns the updated monitor, `404` when it does not exist or `422` with the invalid fields.

###### Example Request Update Monitor

```sh
curl -X PATCH "http://127.0.0.1:8080/api/monitors/{monitor_id}" \
-H "Content-Type: application/json" \
-d '{"name": "Cloudly Game Site", "color": "#9887ef"}'
```

#### Reorder Monitors Endpoint

- **URL**: `/api/monitors/order`
- **Method**: `PUT`
- **Description**: Saves the order in which the monitors are listed, used by the dashboard. Send the ids of all the monitors, each one once, in the new order. New monitors go to the end. Returns the monitors in the new order, or `422` when the list is missing a monitor, repeats one or has an unknown id, which happens when the list in the client is outdated.

###### Example Request Reorder Monitors

```sh
curl -X PUT "http://127.0.0.1:8080/api/monitors/order" \
-H "Content-Type: application/json" \
-d '{"ids": ["{monitor_id_1}", "{monitor_id_2}", "{monitor_id_3}"]}'
```

#### Get Monitor Endpoint

- **URL**: `/api/monitors/<id>`
- **Method**: `GET`
- **Description**: Returns a monitor, or `404` when it does not exist.

###### Example Request Get Monitor

```sh
curl "http://127.0.0.1:8080/api/monitors/{monitor_id}"
```

#### Delete Monitor Endpoint

- **URL**: `/api/monitors/<id>`
- **Method**: `DELETE`
- **Description**: Deletes a monitor and returns `{"data": {"id": "<id>", "deleted": true}}`, or `404` when it does not exist.

###### Example Request Delete Monitor

```sh
curl -X DELETE "http://127.0.0.1:8080/api/monitors/{monitor_id}"
```

#### Check History Endpoint

- **URL**: `/api/checks`
- **Method**: `GET`
- **Description**: Returns the checks of the period, oldest first, with the start and end of the period. Returns at most 20,000 checks: when the period has more, the most recent ones are kept and `truncated` comes as `true`, so the dashboard can say that the period is incomplete. Feeds the dashboard charts and the history of each monitor. Returns `400` with `invalid_range` for an unknown period or invalid dates.
- **Query Parameters**:
  - `range`: Period ending now (optional, `24h` by default). Ignored when `from` and `to` are sent.
    - Type: `String`, `1h`, `6h`, `24h`, `7d`, `30d`, `2m`, `3m`, `4m`, `5m` or `6m` (`m` is a month of 30 days, `6m` is the whole retention)
  - `from` and `to`: Exact period, such as one day picked in the calendar of the dashboard (optional, always together). `to` must be after `from`, with at most 31 days between them. The response comes with `range` set to `custom`.
    - Type: `String`, RFC 3339 date and time
    - **Example**: `from=2026-11-29T00:00:00-03:00&to=2026-11-30T00:00:00-03:00`
  - `monitor_id`: Only the checks of this monitor (optional).
    - Type: `String`
    - **Example**: `monitor_6b10468907e709647062d2fd`

Each check has `id`, `monitor_id`, `status`, `response_time`, `checked_at` and, when present, `status_code` and `error`. Checks are deleted automatically after 6 months by a TTL index on `checked_at`, and together with their monitor.

###### Example Request Check History

```sh
curl "http://127.0.0.1:8080/api/checks?range=7d&monitor_id={monitor_id}"
```

###### Example Request Check History of One Day

```sh
curl "http://127.0.0.1:8080/api/checks?from=2026-11-29T00:00:00-03:00&to=2026-11-30T00:00:00-03:00"
```

#### Incidents Endpoint

- **URL**: `/api/incidents`
- **Method**: `GET`
- **Description**: Returns the incidents that touched the period, newest first: the ones that started in it, ended in it, or are still open. Returns at most 5,000 incidents, with `truncated` as `true` when the period has more, and a `summary` of every incident of the period, whatever `state` and the limit. Feeds the Incidentes page of the dashboard. Returns `400` with `invalid_range` or `invalid_state` for invalid parameters.
- **Query Parameters**:
  - `range`, `from` and `to`: Period, with the same values as the [Check History Endpoint](#check-history-endpoint), `7d` by default.
  - `monitor_id`: Only the incidents of this monitor (optional).
    - Type: `String`
  - `state`: Only the open or only the resolved incidents (optional).
    - Type: `String`, `open` or `resolved`

Each incident has `id`, `monitor_id`, `status` (`offline` or `degraded`), `started_at`, `ended_at` (`null` while it is open), `last_checked_at`, `recovering_since` (set while a `degraded` incident is in its one hour recovery window, otherwise `null`), `checks` (how many slow or failed checks it had), `error` and `last_error` (the first and the last failure reason, when there is one) and `min_response_time`, `max_response_time` and `total_response_time` in milliseconds, to show how slow a `degraded` incident was.

`summary` treats the two kinds differently. A fall ends when the site answers again, so `outages` has `open` (going on) and `resolved` (ended in the period). An instability is an alert, not something resolved: it can last minutes or days, so `instability` has `active` (monitors unstable now, stabilizing ones included), `stabilizing` (the active ones in their recovery window), `alerts` (instabilities that started in the period) and `unstable_ms` (the time of instability inside the period, summed over the monitors, without the recovery windows).

```json
"summary": {
  "outages": { "open": 0, "resolved": 4 },
  "instability": { "active": 2, "stabilizing": 1, "alerts": 33, "unstable_ms": 37282362 }
}
```

###### Example Request Open Incidents

```sh
curl "http://127.0.0.1:8080/api/incidents?state=open"
```

### Example Use Case

#### From Registration to Deletion

```sh
API=http://127.0.0.1:8080

curl -s "$API/api/health" | jq

MONITOR=$(curl -s -X POST "$API/api/monitors" \
  -H "Content-Type: application/json" \
  -d '{"name": "Cloudly Game", "url": "https://cloudlygame.com.br", "type": "http"}' | jq -r .data.id)

curl -s -X POST "$API/api/monitors" \
  -H "Content-Type: application/json" \
  -d '{"name": "Cloudly Game DNS", "url": "cloudlygame.com.br", "type": "dns"}'

curl -s "$API/api/monitors" | jq '.data[] | {id, name, type, status}'

curl -s "$API/api/monitors/$MONITOR" | jq

curl -s "$API/api/checks?range=24h&monitor_id=$MONITOR" | jq '.data.checks'

curl -s -X DELETE "$API/api/monitors/$MONITOR" | jq
```

## Monitor Status

Each monitor is checked when it is registered and then once per `CHECK_INTERVAL`, starting right after the API starts:

- `http` and `api`: a `GET` request to the URL with a 10 second timeout, following up to 10 redirects. The response time is measured until the response headers arrive. When the URL was registered without the scheme, `https://` is checked first and `http://` only when HTTPS does not answer or its certificate is invalid, so the check can take up to 20 seconds. When the certificate fails verification (another domain, expired or untrusted), the request is sent again without verifying it: if the site answers, it is up and only its certificate is wrong, so the check follows the usual rules with `has_ssl` as `false`.
- `dns`: the domain is resolved, and the response time is the lookup time.
- `ping`: three ICMP echo requests, 200 ms apart, each waiting up to 1.5 seconds, without privileges (a datagram ICMP socket, allowed by `net.ipv4.ping_group_range`, the default in Docker). The response time is the median round trip. No answer is `offline` and a lost packet is `degraded`. When the server cannot send ICMP, the check is `unknown` and opens no incident.
- `port`: a TCP connection to `host:port`. The response time is the connection time.

Every `http` and `api` check measures three numbers, stored in `measures` on the check and on the monitor, in milliseconds: `server` (the wait for the first byte of the page, without redirects), `first_visit` (the whole request with its redirects) and `latency` (the TCP connection). The monitor's `metric` chooses which one is its `response_time`. `ping` and `port` only have `latency`.

The periodic checks avoid recording a problem of the server running the API as a problem of the sites:

- **Confirmation**: a check that is `offline` or `degraded` is done again 2 seconds later and only the second result is stored, with `retried` as `true`. A lost packet or a single slow answer is not recorded.
- **Spacing**: the checks of a round start 200 ms apart, so they do not compete for CPU and network at the same instant.
- **Server control**: every round, the API times a connection to the hosts in `CONNECTIVITY_CHECK_HOSTS`. When none can be reached, the server is offline. When the fastest one takes three times its normal and at least 150 ms more, the server's network is slow. When a check of the round failed without an answer, the hosts are checked again at the end of the round, so a network lost in the middle of the round is not recorded as an outage of every site checked after it.
- **Server resources**: a check that fails because the server ran out of its own resources (file descriptors or network buffers) says nothing about the site and makes the round suspect.
- **Slow together**: when at least 60% of the monitors, and at least 3, answer at twice their normal response time and at least 40 ms more in the same round, and they are hosted by at least two different providers, the common cause is the server. The floor is low because it only counts when several sites slow down together: a site that answers in 25 ms and suddenly takes 120 ms, at the same time as sites on other providers, says more about the server than about the site. Slowness of several sites of the same provider is that provider's and is recorded. A monitor whose provider is unknown counts as a provider of its own.
- In those cases the round is suspect: it is run again 5 seconds later and, when it is still suspect, discarded. Only HTTP errors are kept, since the site answered them. The monitors keep their previous status, the log shows `rodada descartada` with the reason and the time of the round is recorded as a [pause](#pauses) of the server network. Many sites down at once while the server reaches the reference hosts is recorded, since it can be a real outage of a shared provider.
- The normal response time of each monitor is the median of its last 30 answers, loaded from the history when the API starts. A suspect round only teaches it once the rounds have been suspect for 30 minutes in a row: a passing slowness of the server, such as a backup or a large download, does not become the normal of the sites, while a lasting change, such as the server moving, becomes the new normal instead of every round being discarded.

Each `http` and `api` check also stores `timings`, in milliseconds and summed over the redirects: `dns` (lookup), `connect` (TCP connection), `tls` (handshake) and `server` (from the request sent to the first byte of the answer). A high `server` comes from the site; high `dns`, `connect` or `tls` on every monitor at once come from the network of the API. A URL that redirects pays a second connection and handshake on every check. When the redirect only moves to another form of the same address (`http` to `https`, adding or removing `www`, same path and query), the final URL is saved when the monitor is registered or its URL is edited, so `youtube.com` is stored as `https://www.youtube.com/`. Any other redirect, such as to a login page, keeps the registered URL and reports the destination in the monitor's `redirects_to`, shown on the Monitores page with a button to use the final URL.

| Status | Color on the dashboard | Meaning |
| ------ | ---------------------- | ------- |
| `online` | Green | Answered with a status code below `400`, the domain resolved, every ping came back or the port accepted the connection |
| `degraded` | Orange | Answered with a status code below `400`, but took more than the [slow limit](#slow-limit) of the monitor |
| `offline` | Red | Answered with `400` or above, timed out, refused the connection, failed TLS without answering or the domain was not found |
| `unknown` | Gray | Not checked yet |
| `maintenance` | Gray, hatched | In a maintenance window: not checked. `measured_status` keeps the status of the last check before it |

### Slow limit

The slow limit is the `slow_after_ms` of the monitor when it has one. Without it, the limit comes from the history: once an hour the scheduler reads the median response time of each monitor over the last 7 days, without offline checks and maintenance, and saves it as `normal_ms`. The limit, saved as `auto_slow_after_ms`, is 3 times the normal time and at least 300 ms above it, never above 1500 ms. A site that answers in 25 ms turns `degraded` above 325 ms, and one that answers in 190 ms above 570 ms. A monitor with fewer than 60 checks in those 7 days uses the default of 1500 ms.

A new monitor is still learning for its first 3 days, from its registration, shown in `learning_ends_at`: its limit starts at 1500 ms and eases down each hour, reaching the automatic one, given in `learned_slow_after_ms`, when the history covers 3 days, so a few hours of checks do not set a tight limit.

A slow check turns the monitor `degraded` only when at least 3 of its last 5 checks were slow. A lone slow check is saved as `online`, with its response time, and shows as a peak on the charts without opening an instability. Other problems, such as packet loss, count on the first check.

| Field | Description |
| ----- | ----------- |
| `response_time` | The main number in milliseconds: the `metric` of an `http` or `api` monitor (`server` by default), the lookup time for `dns`, the median round trip for `ping` and the connection time for `port` |
| `measures` | `server`, `first_visit` and `latency` of the last check, in milliseconds. Omitted for `dns` |
| `has_ssl` | `true` when the site answered over HTTPS, including `http://` URLs that redirect to `https://`. `false` when it answered only over HTTP, shown as **Sem SSL** on the dashboard, or over HTTPS with an invalid certificate, shown as **Certificado inválido**. The monitor stays `online`. Omitted for `dns` and when there was no response |
| `status_code` | HTTP status code of the response, omitted for `dns` and when there was no response |
| `last_error` | Reason of the `offline` or `degraded` status, for example `HTTP 404 Not Found`, `Domínio não encontrado`, `Conexão recusada` or `Tempo limite excedido (10s)`. Omitted when the check succeeded |
| `last_checked` | UTC time of the last check |
| `detected_provider` | Where the site is hosted, read from the answer, see [Providers](#providers). Omitted when unknown |
| `dns_provider` | Who answers the DNS of the domain, read from its name servers. Omitted when unknown |
| `normal_ms` | Median response time of the last 7 days, see [Slow limit](#slow-limit). Omitted before 60 checks |
| `auto_slow_after_ms` | Slow limit drawn from `normal_ms`, used when `slow_after_ms` is not set |
| `learning_ends_at` | UTC time when the monitor will have 3 days of history. Omitted once it has them |
| `learned_slow_after_ms` | The automatic limit once learning ends, so the dashboard can show where the limit is going |

The dashboard shows the protocol next to each URL: **HTTPS**, **HTTP · Sem SSL** when `has_ssl` is `false`, or **HTTPS · Certificado inválido** when `has_ssl` is `false` on an `https://` URL. A long error under the status is cut with an ellipsis to one line of the same width on every row, with the full text on hover. It calculates the overall availability from the monitors that were already checked, counting `online` and `degraded` as available.

## Mocks

Two tools help to see instability and incidents without waiting for a real site to fail.

**Mock server** (`make mock-server`, port `9090`, or `MOCK_PORT`): endpoints with a known behavior to register as monitors, so the real checks, incidents and dashboard run on them.

| Endpoint | Behavior | Shows |
| -------- | -------- | ----- |
| `/ok` | `200` right away | `online` |
| `/slow` | `200` after 4 seconds | `degraded` from the third check, once 3 of 5 are slow |
| `/flaky` | slow 30% of the time | mostly lone peaks on the charts, and a short instability when 3 of 5 checks are slow |
| `/cycle` | slow 5 minutes out of every 15 | instability that starts and stabilizes |
| `/down` | `500` | an incident |
| `/timeout` | hangs for 15 seconds | `Tempo limite excedido (10s)` |
| `/latency?ms=N` | `200` after `N` milliseconds | a monitor's own `slow_after_ms` |
| `/status/<code>` | that status code | any HTTP error |

With the API on Docker, register them as `http://host.docker.internal:9090/slow`. With `make api`, use `http://localhost:9090/slow`.

**Seed** (`make seed`): erases the `trackerbit_mock` database and fills it with six monitors and seven days of checks, one per minute, covering a stable site, daily slowness at lunch time, lone peaks with a slow stretch every 8 hours, incidents, a monitor with a 800 ms limit and a DNS failure, then rebuilds their incidents. The checks follow the rules of the scheduler: the [slow limit](#slow-limit) drawn from the history and 3 slow checks out of 5 for an instability. Each monitor has a provider and a DNS, and TrackerBit is shown stopped for 40 minutes 6 hours ago and with its network down for 6 minutes 2 hours ago, so the [pauses](#pauses) appear on the charts. It refuses any database whose name does not contain `mock`, so it never touches the real data. `go run ./cmd/seed -days 30` changes the period. Run `make api-mock` to start the API on that database with the periodic checks off, since the mock addresses do not exist.

## Pauses

A **pause** is a period in which TrackerBit itself did not check, so a gap in the history is never read as a site going down:

| Reason | When |
| ------ | ---- |
| `network` | A round was discarded because the server could not reach the reference hosts, its network was slow, or several sites on different providers were slow together. Discarded rounds in a row become one pause, with the number of `rounds` and the last reason in `detail` |
| `stopped` | TrackerBit was not running. Every round marks the time it ended in the `scheduler` collection, even with nothing to check, and when the checks start again the time since one interval after the last round is recorded. A restart shorter than two intervals is not recorded |

Pauses open no incident and do not count in the uptime. They come with every check history in `pauses`, and the dashboard draws them as a hatched band, in another tone than maintenance, with the reason on hover. They are kept for 180 days, like the checks.

## Providers

There is nothing to fill in: TrackerBit finds where each site is on its own, and the providers tell the [slow together](#monitor-status) rule apart from slowness of a single provider.

Each `http` and `api` check also tells where the answer came from, saved in the monitor's `detected_provider`. It reads the response headers first (for example `platform: hostinger` or `server: hcdn` for Hostinger, `cf-ray` for Cloudflare, `x-goog-*` or `via: 1.1 google` for Google Cloud, and Vercel, Netlify, GitHub Pages, Fly.io, Render, Railway, AWS, Azure, Fastly and Akamai), then the reverse DNS name of the server's IP (for example `*.googleusercontent.com`, `*.amazonaws.com` or `*.hstgr.cloud`), looked up once per IP. A CDN in front of a site is named instead of its origin, since it is what the visitors reach and it hides the origin.

Every check also saves in `dns_provider` who answers the DNS of the monitor's domain, read from its name servers (for example `*.dns-parking.com` for Hostinger, `*.ns.cloudflare.com` for Cloudflare, `*.awsdns-*` for AWS and `*.dns.br` for Registro.br). A subdomain without name servers of its own uses those of the domain above it, as `app.movtec.com.br` uses those of `movtec.com.br`. Unknown name servers are shown by their own domain. Looked up again every 6 hours. A site can be hosted in one place and have its DNS in another, and if the DNS fails the site is out even with the hosting up.

## Maintenance

A **maintenance window** is for planned work, such as a migration. During it, the monitor is not checked at all: nothing is recorded, no incident or instability opens, and an incident that was open closes at the start of the window. The charts show the window as a hatched band, and the API shows the monitor with `status: "maintenance"`, keeping the status of its last check in `measured_status`. The first round after the window checks it again, and a problem that is still there opens an incident as usual. Checks stored with `status: "maintenance"` by an older version still count for nothing.

`POST /api/maintenances` takes:

- `monitor_ids`: the monitors in the window, at least one.
- `starts_at`: RFC 3339 start (optional). Empty or past means now. Up to 90 days ahead.
- `duration_minutes` or `ends_at`: the end. With neither, the window lasts until it is ended. A window with an end lasts at most 7 days.
- `reason`: optional, up to 200 characters.

A monitor read from the API carries its active window in `maintenance` and the next scheduled one in `next_maintenance`. Deleting a monitor takes it out of its windows. Finished windows are kept for 180 days, like the checks.

## Incidents

Every stored check also updates the incidents of its monitor, whether it comes from the scheduler, from the registration or from an edit:

- A check that is `offline` or `degraded` opens an incident when the monitor has none open, or adds itself to the open one when the status is the same.
- An `offline` incident is resolved by the first check that is not `offline`, at the time of that check.
- A `degraded` incident is resolved only after one hour without slow checks. The first normal check sets `recovering_since` and the incident stays open, shown as **Estabilizando** on the dashboard. A new slow check within the hour clears `recovering_since` and continues the same incident, so a monitor that keeps flapping has one long incident instead of many short ones. Once a check arrives one hour or more after `recovering_since`, the incident is closed with `ended_at` at `recovering_since`, so the hour of stability does not count as instability.
- When the monitor goes from `degraded` to `offline`, or the other way around, the incident is closed and a new one is opened, so each incident has a single status.
- Resolved incidents are deleted automatically after 6 months by a TTL index on `ended_at`, and together with their monitor.

On the first startup with this version, the API rebuilds the incidents from the stored check history with these rules and records it in the `migrations` collection (`incidents_from_checks_v2`), so it runs only once.

## Roadmap

- Manual check endpoint
- Dispatcher and workers coordinated through Redis queues and locks
- Notifications of new and resolved incidents
- Authentication

## License

This project is licensed under the terms of the [Apache License 2.0](http://www.apache.org/licenses/LICENSE-2.0). See the [LICENSE](./LICENSE) file for details.

---
description: Write a small Go server, add the Telltale SDK, and watch its requests in the terminal and the browser.
---

# Trace a Go application

In this tutorial, you write a small web server in Go and let Telltale look inside it. You see the requests that it serves and those that it sends, first in your terminal and then in a browser. It takes about 10 minutes.

## Before you begin

You need:

- `telltale`: see [Install](/install).
- [Go](https://go.dev/dl/) 1.27.4 or later.
- `curl`.
- Ports 8080 and 8081 free on your machine.

## Create the program

1. Make a folder with a Go module in it, and add the Telltale SDK:

   ```sh
   mkdir shop
   cd shop
   go mod init example.com/shop
   go get github.com/flanksource/telltale/sdk@latest
   ```

2. Save this as `main.go`:

   ```go
   package main

   import (
       "fmt"
       "io"
       "log"
       "net/http"
       "os"
       "time"

       telltale "github.com/flanksource/telltale/sdk"
   )

   var client = &http.Client{Transport: telltale.Transport(http.DefaultTransport)}

   func main() {
       agent, err := telltale.Start(telltale.Options{Service: "shop"})
       if err != nil {
           log.Fatal(err)
       }
       defer agent.Close()

       mux := http.NewServeMux()
       mux.HandleFunc("GET /orders/{id}", order)
       mux.HandleFunc("GET /stock/{id}", stock)

       log.Printf("shop is process %d, on http://localhost:8081", os.Getpid())
       log.Fatal(http.ListenAndServe("localhost:8081", telltale.Handler(mux)))
   }

   // order asks the stock service before it answers.
   func order(w http.ResponseWriter, r *http.Request) {
       response, err := client.Get("http://localhost:8081/stock/" + r.PathValue("id"))
       if err != nil {
           http.Error(w, err.Error(), http.StatusBadGateway)
           return
       }
       defer response.Body.Close()
       body, err := io.ReadAll(response.Body)
       if err != nil {
           http.Error(w, err.Error(), http.StatusBadGateway)
           return
       }
       w.Header().Set("Content-Type", "application/json")
       fmt.Fprintf(w, `{"order":%q,"stock":%s}`, r.PathValue("id"), body)
   }

   func stock(w http.ResponseWriter, r *http.Request) {
       time.Sleep(150 * time.Millisecond)
       w.Header().Set("Content-Type", "application/json")
       fmt.Fprint(w, `{"left":3}`)
   }
   ```

To answer for an order, the server asks for its stock, which takes 150 milliseconds. Here the same server answers both, so that you need only one program.

Three lines are for Telltale:

| Line | What it does |
| --- | --- |
| `telltale.Start(…)` | Starts an [agent](/concepts/agents) in the program, so that Telltale can find it |
| `telltale.Handler(mux)` | Lets it record the requests that the server gets |
| `telltale.Transport(…)` | Lets it record the requests that this client sends |

## Start it

```sh
go run .
```

The program says which process it is. Leave it running:

```text
07:01:12 INF shop is process 2425, on http://localhost:8081
```

In a second terminal, check that it answers:

```sh
curl http://localhost:8081/orders/41
```

```text
{"order":"41","stock":{"left":3}}
```

Nothing recorded this request. The agent only waits until somebody asks.

## Find it with Telltale

```sh
telltale agents list
```

Your process is in the table:

```text
╭─────┬───────────┬──────────╮
│Agent│Runtime    │Connection│
├─────┼───────────┼──────────┤
│2425 │go go1.27.5│Connected │
╰─────┴───────────┴──────────╯
```

You can use the number, or the name `shop` that the program gave itself.

## Record its requests

1. Start a recording of 30 seconds, and print each record as it arrives:

   ```sh
   telltale run http --agent shop --duration 30s --follow
   ```

2. In a third terminal, ask for two orders before the time is over:

   ```sh
   curl http://localhost:8081/orders/42
   curl http://localhost:8081/orders/43
   ```

Each `curl` causes three records:

```text
http #1 ← GET http://localhost:8081/stock/42 200 OK 151ms 10B
http #2 → GET http://localhost:8081/stock/42 200 OK 152ms 10B
http #3 ← GET http://localhost:8081/orders/42 200 OK 153ms 33B
http #4 ← GET http://localhost:8081/stock/43 200 OK 152ms 10B
http #5 → GET http://localhost:8081/stock/43 200 OK 152ms 10B
http #6 ← GET http://localhost:8081/orders/43 200 OK 152ms 33B
```

`←` is a request that came in, and `→` is one that the program sent. A record appears when its request has finished, so the order comes last. It took 153 milliseconds, and 152 of them were spent waiting for the stock. Now you know where the time goes.

When the 30 seconds are over, Telltale prints the ID of the run:

```text
Run laptop20261228T045256Z · 30.1s
  http · agent 2425 · … · telltale records http --run laptop20261228T045256Z
```

## Look at it again

The recording is stored. Print it once more, with the ID of your own run:

```sh
telltale trace replay <run id>
```

Or let Telltale add it up. This shows how long requests took, for each direction:

```sh
telltale records http --run <run id> --group-by direction --stats durationMs
```

Add `--json` to `telltale records http --run <run id>` to see everything that a record has, with its headers and bodies.

## Look at it in the browser

1. In the third terminal, start the server:

   ```sh
   telltale serve
   ```

2. Open `http://localhost:8080`. The **Overview** lists your run. Open it to see the same six requests, and select one for its details.

3. Now start a recording from here. Open **Agents**, find **shop**, and select **Arm capture**. Add **HTTP**, and select **Next**.

4. Choose **After a duration**, which is set to 30 seconds. Select **Next**, and then **Start run**.

5. In the second terminal, ask for another order:

   ```sh
   curl http://localhost:8081/orders/44
   ```

The three requests appear on the page as they happen.

## Clean up

Press Ctrl+C in the terminals where `telltale serve` and `go run .` are running. Then remove the folder of the program:

```sh
cd ..
rm -r shop
```

Telltale keeps your 20 newest runs and removes older ones by itself. [Runs and records](/concepts/runs#where-runs-are-kept) says where they are.

## Next steps

- [Instrument a Go application](/go-sdk): logs, spans, SQL, and starting the agent only when you need it.
- [Agents](/concepts/agents): record programs on other machines.
- [Record HTTP with a proxy](/proxies/http): see a program's requests without changing it.
- [Find a slow method in a JVM](/tutorials/diagnose-jvm).

---
description: Attach Telltale to a running Java program, find its busiest thread, and trace the method that makes it slow.
---

# Find a slow method in a JVM

In this tutorial, a small Java program is slow, and you find out why while it runs. You attach Telltale to its Java virtual machine (JVM), look for the busy thread, and measure a method and what it calls. You don't restart the program until you fix it. It takes about 10 minutes.

## Before you begin

You need:

- `telltale`: see [Install](/install).
- A Java Development Kit (JDK), version 11 or later, with `java` and `javac` on your `PATH`. This tutorial was made with 17. A runtime without the development tools isn't enough on macOS.
- macOS or Linux, and the right to attach to your own processes. Some containers and hardened systems don't allow it.

:::warning
Use the program below, not one that others depend on. You let Telltale change a running JVM, and the agent stays in it until it restarts.
:::

## Start a slow program

1. Make a folder, and save this in it as `Shop.java`:

   ```java
   import java.util.concurrent.locks.LockSupport;

   public class Shop {
     public static void main(String[] args) throws Exception {
       Thread worker = new Thread(Shop::run, "checkout-worker");
       worker.start();
       System.out.println("Shop is process " + ProcessHandle.current().pid());
       worker.join();
     }

     static void run() {
       for (int order = 1; ; order++) {
         checkout(order);
         LockSupport.parkNanos(200_000_000);
       }
     }

     static double checkout(int order) {
       double price = price(order);
       double shipping = shipping(order);
       return price + shipping;
     }

     static double price(int order) {
       return 10 + order % 5;
     }

     static double shipping(int order) {
       double cost = 0;
       for (int i = 1; i < 40_000_000; i++) {
         cost += Math.sqrt(i) % 3;
       }
       return cost / 40_000_000;
     }
   }
   ```

2. Compile and start it:

   ```sh
   javac -g Shop.java
   java -cp . Shop
   ```

It prints its process ID. Leave it running:

```text
Shop is process 72139
```

## Attach Telltale

In a second terminal, go to the same folder. Use the process ID that your program printed:

```sh
telltale agents install java --pid 72139 --directory "$PWD/agent" --service checkout --allow-mutation
```

- `--directory` is where the agent's files go. It must be a full path.
- `--service` is the name that you use for this JVM from now on.
- `--allow-mutation` lets you measure methods later, which changes them while you measure.

Telltale prints what it installed, and the program goes on as before. Check that the agent answers:

```sh
telltale jvm status --agent checkout
```

```text
mutations allowed · instrumentation on · 0 patches
```

In the first terminal, the program may print `telltale local agent: EOFException` after a command. It only means that the command closed its connection to the agent.

## Find the busy thread

```sh
telltale jvm threads --agent checkout
```

One thread does nearly all the work:

```text
Threads 12 threads · sampled 100ms
╭──┬────────────────────────┬─────────────┬─────┬──────╮
│ID│Name                    │State        │CPU  │Daemon│
├──┼────────────────────────┼─────────────┼─────┼──────┤
│1 │main                    │WAITING      │0.0% │      │
│2 │Reference Handler       │RUNNABLE     │0.0% │✓     │
…
│14│checkout-worker         │RUNNABLE     │98.0%│      │
…
│18│telltale-agent          │RUNNABLE     │0.0% │✓     │
```

CPU is measured over a tenth of a second. If `checkout-worker` was resting just then, run the command again. The threads called `telltale-…` belong to the agent.

To keep watching instead, use `telltale jvm top --agent checkout`. It refreshes every two seconds, with memory and garbage collection above the threads. Press `q` to leave.

## See what the thread does

Read its stack, with the ID from the first column:

```sh
telltale jvm threads stack --agent checkout --id 14
```

```text
checkout-worker #14 · prio 5 · RUNNABLE · cpu 26.9s
  at Shop.shipping(Shop.java:30)
  at Shop.checkout(Shop.java:20)
  …
```

Run it a few times. You see `shipping` often, and otherwise `LockSupport.parkNanos`, where the program rests between two orders. A stack is only one moment, though. It shows where to look, not how long anything takes.

## Measure the method

Trace `checkout`, and everything that it calls, for three seconds:

```sh
telltale jvm trace --agent checkout --allow-mutation --duration 3s --targets '[{"class":"Shop","method":"checkout"}]' --follow
```

Each call is one block, with its argument, its result, and its time. Below it is what it called:

```text
07:00:43.520 checkout-worker Shop.checkout(24) → 15.499943445701028 521.1ms
07:00:43.520 checkout-worker ├─ Shop.price 19µs
07:00:43.520 checkout-worker └─ Shop.shipping 520.6ms
07:00:44.246 checkout-worker Shop.checkout(25) → 11.499943445701028 520.8ms
07:00:44.246 checkout-worker ├─ Shop.price 36µs
07:00:44.246 checkout-worker └─ Shop.shipping 520.6ms
```

Of the 521 milliseconds, `shipping` takes nearly all, and `price` almost nothing. You found the slow method.

## Find out why

Look at the arguments and results of `shipping` alone. `jvm watch` is like `jvm trace`, without the calls inside:

```sh
telltale jvm watch --agent checkout --allow-mutation --duration 3s --targets '[{"class":"Shop","method":"shipping"}]' --follow
```

```text
07:00:46.534 checkout-worker Shop.shipping(28) → 1.4999434457010277 526.1ms
07:00:47.267 checkout-worker Shop.shipping(29) → 1.4999434457010277 516.1ms
07:00:47.993 checkout-worker Shop.shipping(30) → 1.4999434457010277 522.7ms
```

The order is different each time, but the result is always the same. The program works out one number again for every order.

You have the source here. For a program where you don't, read what is really running:

```sh
telltale jvm decompile --agent checkout --class Shop
```

## Fix it, and check

1. Stop the program with Ctrl+C in the first terminal.

2. In `Shop.java`, replace the method `shipping` with these lines, which work out the number once:

   ```java
     static final double RATE = rate();

     static double shipping(int order) {
       return RATE;
     }

     static double rate() {
       double cost = 0;
       for (int i = 1; i < 40_000_000; i++) {
         cost += Math.sqrt(i) % 3;
       }
       return cost / 40_000_000;
     }
   ```

3. Compile and start it again:

   ```sh
   javac -g Shop.java
   java -cp . Shop
   ```

4. The new process has no agent yet. In the second terminal, attach one with the new process ID, and trace `checkout` again:

   ```sh
   telltale agents install java --pid <new process ID> --directory "$PWD/agent" --service checkout --allow-mutation
   telltale jvm trace --agent checkout --allow-mutation --duration 3s --targets '[{"class":"Shop","method":"checkout"}]' --follow
   ```

A call now takes well under a millisecond, most of it for measuring:

```text
07:00:50.279 checkout-worker Shop.checkout(114) → 15.499943445701028 102µs
07:00:50.279 checkout-worker ├─ Shop.price 6µs
07:00:50.279 checkout-worker └─ Shop.shipping 5µs
```

## Clean up

When a trace ends, Telltale puts the original methods back. `telltale jvm status --agent checkout` still says `0 patches`.

There is no command that takes the agent out of a JVM. It ends with the process, and a new process starts without it. So press Ctrl+C in the first terminal. Then delete the folder that you made. It holds the agent's files, with a private token for each process that you attached to.

## Use it on a real application

- **A method that is called often** fills the recording with calls that don't matter. Keep the slow ones with `--min-cost 250ms`, or those that failed with `--exceptions-only`.
- **To only look**, leave out `--allow-mutation` when you install. Threads, memory, and classes can still be read, and HTTP, SQL, and messages recorded, but `jvm trace` and `jvm watch` are refused.
- **If you don't know which method to trace**, record a profile with `telltale jvm profiler --agent checkout --duration 30s`.

## Next steps

- [JVM diagnostics](/jvm-diagnostics-port): every command, and the same in the browser.
- [Install the Java agent](/java-agent): on another machine, or in Kubernetes.
- [jvm_trace](/traces/jvm_trace): choose which calls to keep.
- [JVM support snapshots](/jvm-snapshot): collect the evidence in one file.

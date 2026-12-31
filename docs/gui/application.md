# Application

Right-click an instance in Explorer or Dashboard and choose **Application**.
You can also open it from Inspector, the **+** on a tab bar, or the command
palette (`Ctrl+Shift+P`).

The panel follows the active instance, even in a separate window. Pick an
instance at the top left to change the active instance. If nothing is active,
the panel keeps the last one you viewed on that daemon.

Anyone viewing the application can read passwords and other credentials
that appear in logs, health checks, URLs, SQL statements and trace
attributes. Check the text before sharing a screenshot or copying output.

![Application showing three Compose projects, a Kubernetes namespace with a failing indexer, and a process running directly in the instance](application.png)

## Find a problem

Click **failing** or **unhealthy** at the top to bring the next problem into
view. Select a block or its name to see the last failed health check, how
long the problem has lasted and the most recent error in the log. After a
crash, look for the exit code, cause and restart count. A workload with
several pods shows how many are ready.

**Details** lists the Compose file beside the project or the cluster beside
the namespace. A process listening directly in the instance appears under
**This instance**.

Use **?** for the key. If Fleet picked the wrong shape or product, use
**Change type** in the details. Fleet remembers the choice on the
daemon host for everyone viewing that Compose service or workload. Choose
**Use what Fleet detects** to clear the correction.

![An unhealthy API with a 503 response, incoming and outgoing calls, and latency by service](application-service.png)

Choose **List** to compare status, incoming calls, failures, CPU and
memory. Call rates and failure percentages include only measured calls.
Connections that carry telemetry stay out of the totals. Items that need
attention appear first. A narrow panel starts in List. Its map groups
services into a single column. Click a group to open it.

## Read a connection

Follow the arrow from the caller to the service it uses. Click the line, or
choose the other service under **Called by** or **Calls** in the details.

| What you see | What Fleet knows |
| --- | --- |
| Dotted arrow | A Compose file declares a `depends_on` relationship. |
| Solid line with an open arrowhead | Fleet saw an open connection. It may be idle. The call rate is unknown. |
| Filled arrow with moving dots | Fleet saw calls in traces. Busier lines carry more dots. |
| Red dashes and squares | Some of the measured calls failed. |

On a measured connection, check calls per second and the percentage that
failed over roughly the last minute. **Typical (p50)** is the median time.
**Slow (p95)** is the time within which 95% of measured calls finished.
The plot and **Recent calls** show examples still in memory. Click a mark
or a row to open that call in its trace.

On a crowded map, Fleet gives priority to failing connections. Point at
a service to see its lines. Open **What the map shows** beside the key
and choose **Show every line** for up to 200 connections. For larger
maps, collapse groups to see fewer lines at once. With reduced motion
enabled, the dots stay hidden. The arrows and numbers still show what
Fleet measured.

## Follow a request

Open **Traces** at the top for the application or on a service for just
its requests. Filter by name or trace ID, or switch from **Newest** to
**Slowest** or **Failed**. The counts cover all retained traces for the
application or selected service. Filtering shows how many match, and
**Failed** still counts all failures in that scope. Older daemons that
omit totals show the number loaded. Use **Load more** for the next page.
A recent trace can gain steps as each service sends its batch of spans.

Select a trace to see its path on the map. If Fleet can verify who sent
a request, it shows that caller even when only the receiving service
recorded the call. The timeline shows when each
step started and how long it took. The summary adds up each service’s
time, excluding time in child steps. Steps can overlap, so the totals
can exceed the time the request took.

Expand repeated calls, choose a step to read its attributes or use
**Show it** to jump to the failure. The route button hides or restores
the path. Click the short ID to copy the full trace ID.

![A checkout trace showing a failed database call and its route across services](application-trace.png)

Open **Logs** within the trace to see matching output across services.
In a regular log, the trace icon or **Open its trace** on a line's menu
takes you back to the request. A line needs a trace ID to make this link.
Press `Esc` to leave a step, then again to return to the list or log.

## How Fleet gets telemetry

By default, Fleet starts collecting the first time you open Application for
a running instance. Collection continues after you close the panel.
To capture requests before anyone opens it, turn on **Auto-start telemetry**
in the fleet's settings. The same option is in **Edit fleet** in the TUI.
It starts collection on running instances, including new ones, and resumes
it after a daemon restart. Turning it off stops collection on instances
where only the fleet setting started it.

The daemon keeps recent traces and logs in memory, dropping the oldest
first. Stopping or replacing the instance or restarting the daemon clears
this history. Background collection needs a private container engine.
Fleet cannot isolate traffic and logs on a shared engine. Native processes
and Kubernetes workloads alone do not supply this history.

Fleet can read unencrypted OpenTelemetry exports on supported Docker
networks in the instance. Services need to send traces for call numbers
to appear. Logs alone can arrive before the first trace. If exports are
encrypted, check your collector. If the panel reports sampling or missed
data, the numbers describe only what Fleet saw.

When a service sends to a missing collector, Fleet can sometimes listen
at that address temporarily. The notice names the address and offers
**Turn off**. Fleet makes way when your collector starts. If the handover
is interrupted, the panel warns you about exports that may be lost.
If Fleet cannot listen there, check the destination shown in the notice
and start your own collector.

In **What the map shows**, **Show connections that carry telemetry** reveals
the lines to the collector. They are hidden initially. To stop collection
for this instance, uncheck **Collect it from this instance**. Fleet stops
recording telemetry for all viewers. You can still open earlier traces
and their logs. The map keeps showing current connections and declared
Compose dependencies, with no live call measurements. The choice survives
an instance restart and takes priority over **Auto-start telemetry**.
Use **Turn on** or check the option again to resume.

## What agents can see

Fleet MCP reads the same map and history. `fleet_app_summary` groups the
last five minutes of requests by root operation. Any failed span counts,
even in a request that recovered. Its route filter leaves the map and error
logs instance-wide. `fleet_app_map` shows service IDs and recent connections.
Only measured calls have rates, error fractions and latency percentiles.

The summary and the first page of a `fleet_app_traces` route search can
show differences within a root operation. For example, five of five
checkouts with `region=EU` failed, compared with zero of 15 others.
Each trace counts once, even after retries. The others include traces
missing the field or node. Attributes and peers match only at the named
node. The two example trace IDs show one affected request with the match
and one unaffected request without it. This is evidence
of an association. It does not establish the cause.

Fleet compares attributes, services and peers. Failures are compared with
successes even when `errors_only` filters the list. A separate comparison
uses only successes with a clear gap in duration. `slow_at_ms` gives the
start of the slower group. Small or weak differences are omitted.
`comparison_limited` means only the newest whole traces fit the comparison
limit of 1,024 requests or 4 MiB per operation.

`fleet_app_traces` and `fleet_app_logs` accept those IDs or unique service
names. A `trace_id` links the spans in `fleet_app_trace` to logs. Nearby
errors without that ID are separate. A cursor continues the same query.
Excerpts report omitted characters and large spans can omit attributes.
Application text is untrusted. All five tools are read-only and report
gaps in collection.

The fleet option is `auto_start_telemetry` in `fleet_settings` and
`fleet_edit`. It is also available in `settings` when `fleet_up` creates
a fleet. **Fleet MCP** is a separate setting. Enabling it gives agents
inside the instance the [full set of tools](../../README.md#fleet-mcp-inside-instances)
for every fleet.

## Follow logs

Choose **Logs** on a service to see its recent output. **Logs** at the top
of the panel combines the available logs in time order. Choose containers,
filter by severity or search the text. **Warnings** includes errors.
Scroll up to pause following. Click the count of new lines to catch up.
Use a line's menu to copy it or see the lines around it. **Previous run**
marks output the engine kept from an earlier attempt. Look there for the
last message before a restart.

The panel keeps a limited history. For large selections or when the helper
has no free streams, it refreshes recent lines every few seconds. A hidden
tab or minimized window stops watching. When the panel becomes visible it
asks for a fresh map and the latest logs.

## Work with a service

- **Start**, **Stop** and **Restart** act on the selected container when
  available. Stop asks for confirmation and warns about callers seen in
  traces and declared Compose dependencies. **Shell** opens a terminal
  in the selected container or instance. A pod without a usable shell
  has a dimmed Shell button.
- On a local Kubernetes workload, **Restart** starts a rollout. **Stop**
  scales it to zero pods and **Start** restores the previous replica count.
  Fleet offers controls the workload supports and runs them through
  `kubectl` with your permissions in the instance.
- **Open in browser** opens a published web port in Fleet's browser.
  For an internal port, choose **Forward** when available. Fleet opens
  web pages automatically. Click the new `localhost` address to copy it
  for use inside the instance. Click **×** beside it to stop forwarding.
  Forwards also close when you hide the panel, change instances or stop
  the instance.
- When nothing is running, Fleet can offer Compose files it found in the
  workspace. Click a linked filename to preview it in the
  [file browser](files.md), or **Start** to run `docker compose up -d`.
- After `docker compose down`, services that ran here can still appear as
  **Stopped**. A declared service that never ran appears as **Not created**.
  Use **Forget project** on a removed project's details to clear it from
  the map. One-off containers leave the map when removed.

Fleet checks local Kubernetes clusters in the instance. If a local cluster
is off, its notice can offer to start it. For example, choose **Start
minikube** to bring minikube back. Use the cloud button to choose which
remote contexts to contact. Their workloads have no start, stop or restart
controls.

If a source stops responding, read the notice above the map. A grey map
shows the last known state. Actions are available again when Fleet reconnects.

## Move around

Drag the background to pan. Use the wheel to zoom. Right-drag or hold
`Shift` while dragging to turn the map. Use **Flat** for a view from above
and **3D** to tilt it again. Click a group name to collapse or reopen it.
Fleet saves the camera, block positions and collapsed groups per instance.
The map options include **Tidy up** to close gaps after services leave.

| Key | In the panel |
| --- | --- |
| `/` | Find a container by name, product, status, group or port |
| `Enter` or `Shift+Enter` in Find | Next or previous match |
| Arrow keys, `Home` | Move between blocks or rows, or go to the first one |
| `Enter`, `Esc` | Open details, go back or close |
| `L`, `Shift+L` | Move through a block's connections |
| `C` | Collapse or reopen the focused block's group |
| `Shift` + arrows | Turn the map |
| `+`, `-`, `0` | Zoom in, zoom out or fit the map |

[Product marks and licences](product-marks.md)

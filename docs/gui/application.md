# Application

Right-click an instance in Explorer or Dashboard and choose **Application**.
You can also open it from Inspector, the **+** on a tab bar, or the command
palette (`Ctrl+Shift+P`).

The panel follows the active instance, even in a separate window. Pick an
instance at the top left to change the active instance. If nothing is active,
the panel keeps the last one you viewed on that daemon.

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

The dotted arrows follow `depends_on` in Compose. Click one to see which
service needs the other. On a crowded map, point at a service to see its
lines. Use **?** for the key. If Fleet picked the wrong shape or product,
use **Change type** in the details. Fleet remembers the choice on the
daemon host for everyone viewing that Compose service or workload. Choose
**Use what fleet detects** to clear the correction.

![Details for an unhealthy API, with the latest 503 response and the services that depend on it](application-service.png)

Choose **List** to compare status, CPU and memory. Items that need attention
appear first. A narrow panel starts in List. Its map groups services into a
single column. Click a group to open it.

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
  available. Stop asks for confirmation and names the Compose services that
  depend on it. **Shell** opens a terminal in the selected container or
  instance. A pod without a usable shell has a dimmed Shell button.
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
| `L`, `Shift+L` | Move through a block's dependencies |
| `C` | Collapse or reopen the focused block's group |
| `Shift` + arrows | Turn the map |
| `+`, `-`, `0` | Zoom in, zoom out or fit the map |

[Product marks and licences](product-marks.md)

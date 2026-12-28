# Features

A tour of every page in TainerHub.

The menu across the top has **Overview**, **Containers**, **Stacks**, **Resources** and **Hosts** for everyone. Admins also see **Audit**, and admins with every host also see **Users** and **Settings**. The bell opens [Alerts](#alerts) and shows how many problems are open. Your account menu (the badge with your initials, top right) has **Account & sign-in** and **Sign out**.

What you can do on each page depends on your role: see [Roles](#roles). Scripts can do the same through the API with an [API token](#api-tokens). On a phone, see [Phone layout](#phone-layout).

The dot next to the search box shows the live connection to the hub. Green means updates are arriving. Amber means the page is reconnecting.

Live updates don't move the page while you use it. Numbers change in place, but rows keep their order until you pick a sort, click the current sort again, come back to the page, or leave it untouched for a minute. On iPhone and iPad, the page also stays where you are when something above you changes size, such as a new alert.

## Overview

<img src="images/overview.png" width="900" alt="The Overview page: counters for hosts, running, stopped and alerts, the fleet map with a block for nas and server-1, the Needs attention card for an unhealthy container, and Top consumers">

The Overview shows your whole fleet at a glance.

- **Counters**: hosts connected (for example `2/2`), running and stopped containers, and **Alerts** (unhealthy containers plus offline hosts).
- **Fleet map**: one block per host, with a bar per container showing its CPU and memory. CPU is the container's [share of the host](#how-container-cpu-is-shown), so it adds up to the host's own figure. Sort by **CPU**, **Memory**, **Storage**, **Name** or **Status**. Sorting by **Storage** shows each container's disk use in place of its memory. Click a host's name to see its containers, or a container to open its [details](#details-panel).
- **Needs attention**: unhealthy containers and offline hosts, with **Restart** (operators) and **View logs** for the first one. When nothing is wrong it says so.
- **Top consumers**: the containers using the most CPU or memory right now. Switch between **By CPU** and **By memory**.
- **Live activity**: containers starting, stopping and changing health, hosts connecting or going offline, and actions people take, as they happen. **Audit log** links to the full record (admins).

## Containers

<img src="images/containers.png" width="900" alt="The Containers page grouped by host, with the All, Running, Stopped, Issues and Updates buttons">

Every container on every host in one list.

### Finding containers

- **View buttons**: **All**, **Running**, **Stopped**, **Issues** (unhealthy, restarting, dead, or exited with an error code) and **Updates** (a newer image is available; this button only appears when there is one).
- **Filter**: matches the container name, image, stack and host.
- **Group by** **host**, **stack** or **state**. Each group folds. **Collapse all** / **Expand all** folds or opens every group. TainerHub remembers your choice in your browser.
- **Sort** by clicking a column heading.
- **One host only**: click a host's name on the Overview or Hosts page. A **Host:** chip appears, with **N ports in use** beside it (see [Ports on a host](#ports-on-a-host)). Click the chip's `×` to show every host again.

| Column | Shows |
| --- | --- |
| **Container** | Name, stack and host. Click the name for the [details panel](#details-panel). |
| **Image** | The image, with an **update** badge when a newer one is available. |
| **Ports** | Published ports as links to `http://<host address>:<port>`. A container in another container's network shows **via** *that container*. |
| **Status** | Running, stopped, unhealthy and so on, with the uptime. |
| **CPU**, **Memory** | Live use. CPU is the container's [share of the host](#how-container-cpu-is-shown); hover it for the cores it keeps busy. An idle container shows **0%**; **–** means no figure yet. |
| **Disk** | The container's [storage](#details-panel): what it wrote, plus the volumes and host folders it mounts (not its image). Hover for the breakdown. Containers not measured yet show **–** and sort last. |

### How container CPU is shown

A container's CPU is shown as its share of the whole host, the same scale as the host's own CPU: on a 12-core server, a container keeping one core busy shows **8.3%**, and the containers' figures add up to roughly the host's. The cores it keeps busy show alongside, in the tooltip and in the details panel (**8.3%**, **1.00 core of 12**). `docker stats` counts the other way (100% is one core, so the same container shows 100%, and a busier one can pass 100%); the [API](api.md) sends that figure. A figure turns amber from 50% of the host and red from 80%.

### Container actions

Operators and admins have **Logs**, **Stop** or **Start** (**Resume** for a paused container), **Restart** and **Remove** on each row. Viewers have **Logs** and **Details**.

**Stop** is also offered for a container stuck in a restart loop, so you can end the loop.

The `…` button (**More actions**) adds:

| Action | What it does |
| --- | --- |
| **Details** | Opens the [details panel](#details-panel). |
| **Terminal** | Opens a [shell](#terminal) in a running container. Admins only. |
| **Pause** / **Resume** | Freezes and unfreezes the container's processes. |
| **Kill** | Sends `SIGKILL` at once, with no clean shutdown. |
| **Update this container** | Pull & recreate: pulls the newest version of the image and replaces the container with an identical one. If the new one doesn't start, the old one is put back. Any container, in a stack or not (see [Updating one container of a stack](#updating-one-container-of-a-stack)). The details panel has the same **Update** button when the image has a newer version. TainerHub's own containers have **Update…** instead, which explains how they're updated ([below](#tainerhubs-own-containers)). |
| **Update via its stack** | Opens the container's stack on the Stacks page, to update all its containers together. For containers that share a compose project with others, or belong to a stack TainerHub manages. |
| **Move to another host…** | See [Moving a container to another host](#moving-a-container-to-another-host). Admins only, standalone containers. |
| **Move with its stack…** | Opens its stack, which you can [move](#moving-a-stack-to-another-host). Admins only. |

**Stop**, **Kill**, **Remove** and **Update this container** ask you to confirm first.

**Removing a container** deletes it even if it's running. Its image is kept, and so are its named volumes unless you are an admin and tick the box to remove them too. Volumes that other containers still use are always kept, and TainerHub tells you which. A container that belongs to a stack comes back the next time the stack is deployed.

#### Updating one container of a stack

**Update this container** works on any container, including one service of a compose project or of a stack TainerHub manages. Only that container is replaced; the confirmation says what else it touches:

- **The rest of the stack** keeps running on its current images. The stack's **Pull & redeploy** still updates them all together.
- **Compose doesn't undo it.** The new container keeps its compose labels and gets the new image's ID in `com.docker.compose.image`, so a later `docker compose up` (or **Deploy**) leaves it on the new image.
- **A compose file that names another tag.** If the stack's compose file has a different image for that service (say `app:1` while the container runs `app:latest`), the confirmation warns that redeploying the stack puts the file's image back. Change the file to keep the update. It also warns when the stack runs a [rollback](#rolling-back-a-stack).
- **Containers in its network** (`network_mode: "service:x"` or `--network container:x`, such as apps behind a [VPN gateway](#routing-containers-through-a-vpn)) lose networking while x is replaced. The confirmation names them, and afterwards TainerHub recreates them, with the same settings and image tag, so they run in the new x's network; running ones start again. Compose recreates them once more on the next `docker compose up`, because it ties them to x's container ID; nothing goes back to an old image.
- **If the new container doesn't start**, the old one is put back and the containers in its network are restarted.
- It's refused while a job (a deploy, an update, a move) is running for the stack.

#### TainerHub's own containers

The hub, its database and the agents get extra warnings.

- **Actions the agent refuses**: Stop, Kill, Pause, Remove and Pull & recreate on anything in the compose project the agent itself runs in (on the hub's server, that includes the hub and its database). The dialog says why and gives the commands to do it on the server yourself, for example `docker stop tainerhub`, and `docker compose -p tainerhub up -d` to bring it back.
- **Actions that go through**: the dialog says what breaks and you tick a box first. Removing an agent cuts its host off until the agent runs again. Stopping or removing the hub or its database takes TainerHub down for every host.
- Deleting or pruning TainerHub's own volumes, or removing its networks, asks the same way.
- They can't be moved to another host, and they're updated from the [update card](#update-card) on the Hosts page. When one has a newer image, its **More actions** menu and its details panel have **Update**, which says why and opens the Hosts page.

#### Containers in another container's network

A container started with `network_mode: "service:x"` or `--network container:x` (as with a [VPN gateway](#routing-containers-through-a-vpn)) shows **via x** in the Ports column, and its ports are listed on x.

- Stopping, killing, restarting or removing x warns first: the containers in its network lose all networking until they're restarted, or recreated if x is gone.
- **Update this container** on x recreates them afterwards so they join the new x (see [Updating one container of a stack](#updating-one-container-of-a-stack)). TainerHub won't move x to another host while others use its network: put them in one compose stack and move that.

### Details panel

<img src="images/container-details.png" width="900" alt="The details panel for files-filebrowser-1: Logs, Terminal, Stop, Restart and Remove buttons, CPU and memory, and the Storage card listing what the container wrote, its volume with the folder on the host, and a host folder with Measure now">

Click a container's name, or **More actions → Details**. The top of the panel has the same buttons as the row (**Logs**, **Terminal**, **Stop** or **Start**, **Restart**, **Remove**, and **Move…** for admins), the [Automatic updates](#automatic-updates) switch for admins, and live **CPU**, **Memory** and **Network**. See [Container network figures](#container-network-figures).

**Storage** shows the disk space the container uses, with a line for each part so the lines add up to the total:

- **Written by the container**: its own writable layer (what it wrote outside its volumes and folders, not the image).
- **Each volume**, by name (unnamed ones by their short ID), biggest first, with the folder where Docker keeps its files on the host (`/var/lib/docker/volumes/<name>/_data` by default). A network share volume says **network share** and isn't counted.
- **Each host folder** it bind-mounts (`-v /opt/app:/data`), biggest first, with when it was last measured. Only this host's own disk counts: a folder on a network share shows **network share (cifs)** and isn't measured, and a share or disk mounted inside a folder is named under it and left out. System paths such as the Docker socket and `/etc/localtime` aren't listed.

A volume or folder used by several containers counts for each. TainerHub's stacks folder (`/opt/tainerhub/stacks`), which the agent mounts to run stacks, isn't counted for any container: it holds the stacks' own files, which their containers already count, and counting it gave the agent the size of every stack. Measuring reads file sizes, never contents. The agent measures the writable layer and volumes a minute after it connects and then every half hour, and host folders every 6 hours, using a short-lived helper container at the lowest CPU priority. A folder that takes over 2 minutes shows **at least** what was counted. Operators can click **Measure now** to measure the folders straight away. **Not measured yet** means the first measurement hasn't run; if it stays, update the host's agent on the Hosts page.

Below that, the panel shows:

- **History**: charts of the container's CPU, memory, storage and network. See [History charts](#history-charts).
- **Overview**: image and image ID, when it was created and started (or exited), restart policy (with a warning if it's `no`), the command, and resource limits or the privileged flag when set.
- **Health check**: current status and recent results, if the container has one.
- **Ports**: each published port as host address and port → container port, for example `8080 → 80/tcp` (all addresses) or `127.0.0.1:9000 → 9000/udp` (this host only), with a link to open it. Exposed ports that aren't published come after. A stopped container shows the ports it will take when it starts.
- **Networking**: network mode, and each network with its IP address.
- **Mounts**: volumes and bind mounts, read-only ones marked. Host folders show their measured size, and a **network share** badge when they're on one.
- **Labels** and **Environment**.

Some of this often holds secrets, so only admins see it in full. Everyone else sees variable and label **names** but not their values (Compose and image labels such as `com.docker.compose.*` stay visible), the program but not its arguments, and health-check pass or fail but not its output. Admins can click **Show values** / **Hide values** under Environment.

Press `Esc` to close the panel.

### Logs

<img src="images/logs.png" width="900" alt="The live logs drawer at the bottom of the Containers page">

**Logs** opens a drawer with the last 500 lines, then follows the log live. Everyone can read logs. You can:

- filter lines by text,
- turn **Wrap** and **Auto-scroll** on or off,
- **Clear** the view,
- **Download logs** as a file.

Press `Esc` to close the drawer.

You can have up to 4 log streams open per host and 8 in all, across tabs and scripts; all users together can have 16 per host. Past that you see "you have too many log streams open": close a drawer or tab you no longer need.

### Terminal

<img src="images/terminal.png" width="900" alt="A terminal into a container">

Admins can open a shell in any running container: **More actions → Terminal**, or **Terminal** in the details panel. It runs in the browser over the agent's existing connection, so no extra ports are needed.

Pick **Shell (bash or sh)** to try bash and fall back to sh, pick `sh` or `bash`, or type another command such as `python3`.

Only admins can open terminals, because a shell sees everything in the container, including values hidden from other roles. Each terminal is recorded in the audit log.

### Moving a container to another host

Admins can move a **standalone container** (one started with `docker run` or another tool, not part of a compose project): **More actions → Move to another host…**, or **Move…** in its details panel. Containers in a compose project, including those made with **New container**, move [with their stack](#moving-a-stack-to-another-host).

Pick the host. Each one shows its CPU and memory now and after the move, and the one with the most room is suggested. TainerHub checks both hosts and shows what will happen, or what's in the way. Then it:

1. Pulls the image on the new host while the container still runs.
2. Stops it on the old host. **It's down from here** until it runs on the new one.
3. Copies its volumes, and any host folders you ticked, through the hub, keeping owners and permissions.
4. Creates it on the new host with the same settings (command, environment, labels, ports, restart policy, limits, volumes, networks), as Pull & recreate does. A running container is started and TainerHub waits until it's healthy. A stopped one stays stopped.
5. Removes the old container. **Its volumes stay on the old host** as a backup until you click **Delete old copy** in the details panel.

If a step from 2 on fails, TainerHub removes what reached the new host and starts the container on the old host again. Moves are written to the audit log.

What moves and what doesn't:

- **Volumes**, including unnamed ones, are copied. An unnamed volume keeps its name on the new host, so the data comes along. A volume other containers also use is copied, and the old copy stays for them.
- **Host folders** (`-v /srv/app:/app`) are listed with a box to copy each one. Under a ticked folder, **Leave out** takes subfolders to skip, separated by commas (`cache, logs/old`). For folders you don't tick, confirm that the new host has its own copy at the same path.
  - The path on the new host must be missing or hold only empty folders. A folder with files, a file, or a system path (`/etc`, `/var/lib/docker`, the Docker socket) can't be copied, and the dialog says why.
  - A folder on a network share can't be copied: mount the same share on the new host. A share mounted inside a folder arrives as an empty folder.
  - The old folder stays on the old host; delete it yourself when you're done. Folder sizes aren't counted in the room check.
- **Volumes on NFS, CIFS or other drivers** aren't copied: the new host needs a volume of that name already.
- **Networks**: Docker's own are used as they are, and networks the new host already has are joined. A missing bridge network is created. A missing overlay or macvlan network blocks the move: create it first.
- **The image tag** is pulled again, so if it now points to a newer version, the moved container runs that.

A move can't start when the new host already has a container or volume of that name, a published port is taken there, or there isn't enough disk space. Containers that use another container's network, volumes (`--volumes-from`) or links, or an image without a name, can't be moved, and neither can a VPN gateway others use: move them together as a stack. Both hosts need an up-to-date agent.

### Image updates

The hub has each host check for newer images 2–3 minutes after its agent connects, then every 6 hours (set `TAINERHUB_UPDATE_CHECK_HOURS` on the hub; `0` turns this off). The agent compares the image each container runs with the registry's current version of its tag. A container on an older image gets an **update** badge.

- Each container is compared on its own: two stacks that use `postgres:16` each show their own answer.
- The badge goes away as soon as the container runs the newer image, without waiting for the next check.
- Images pinned by digest (`image@sha256:...`) are never reported as outdated, and neither are images built on the host.
- Operators can click **Check for updates** on the Containers page to check every online host now. Hover over it to see when the hosts were last checked. The [Stacks page](#stacks) and each stack's page have the same button.
- Agents also check on their own every 6 hours, without registry logins, unless the hub checked in the last 5 hours.

To update:

- **Any one container**: **More actions → Update this container** (Pull & recreate), in a stack or not.
- **A whole stack**: **Pull & redeploy** on its stack.
- **TainerHub's own containers**: the [update card](#update-card) on the Hosts page.

To have this done for you at night, use automatic updates.

### Automatic updates

Automatic updates are off until an admin turns them on for a stack or a container, one at a time:

- **A stack**: the **Automatic updates** switch on the stack's page (stacks TainerHub manages). The Stacks list shows an **auto** badge.
- **A container**: the same switch in its details panel. That includes a service of a compose project TainerHub doesn't manage (started by hand or another tool), which has no stack switch; containers in its network are recreated to join it, as with **Update this container**. A container of a stack TainerHub manages has no switch of its own: turn it on for the stack, whose updates record a rollback point, roll back automatically if they fail and won't deploy unsaved edits. Updating stack members one by one at night would skip all three.

<img src="images/stack-auto.png" width="900" alt="A stack page with the Automatic updates switch on, its next window and the last result: updated to the newest image">

**When.** Under **Settings → Automatic updates**, choose the **Days**, a **Start time**, a **Time zone** and how long to keep starting updates (2 hours by default). The default is every day at 03:00. An empty time zone means the hub's local time, which is often UTC; **Use my time zone** fills in your browser's. The switch at the top pauses every window without forgetting what was opted in. **Run now** runs straight away, even while paused.

<img src="images/auto-updates.png" width="760" alt="Settings: the Automatic updates card with the window (days, start time, time zone, how long to keep starting updates), Run now, the opted-in targets and the recent results">

**What happens in a window:**

1. Each host with opted-in targets runs a fresh image update check, with the saved registry logins.
2. A container is updated when its image has a newer version. A stack is updated when any image it runs, or its compose file names, has one.
3. A stack gets **Pull & redeploy** and a container gets **Pull & recreate**, as if you'd clicked them.
4. The hub waits up to 2 minutes for the containers to run, and to be healthy if they have a health check. A one-off service that exits with code 0 counts as fine.
5. If a stack's update fails or its containers don't come up healthy, and **Roll back automatically if the update fails** is ticked (the default), the hub [rolls the stack back](#rolling-back-a-stack). Later windows skip it until someone clicks **Return to latest**. A container whose new version won't start is put back by Pull & recreate. One that starts but isn't healthy in time is marked **failed**.
6. The result (**ok**, **rolled back**, **failed** or **skipped**, with the reason) shows under the switch and under **Recent automatic updates** in Settings. Each update is written to the audit log (actor `automatic updates`) and the live activity feed.

Up to 4 hosts are worked on at once; targets on one host go one after the other. Targets not reached when the window ends wait for the next one.

**Safety rules:**

- Nothing is updated unless an admin opted it in. Turning a target on or off, changing the window and **Run now** need a [recent sign-in](#the-fresh-sign-in-rule), can't be done with an API token, and are audited.
- TainerHub's own containers are never updated automatically.
- A target is skipped when its host is offline, a job is already running for it, or a stack has saved changes that aren't deployed. Stacks TainerHub never deployed, rolled-back stacks and VPN gateways that others use are skipped too.
- Images pinned by digest can't be opted in.
- A stack that builds images is updated only when one of its pulled images is newer; then it's rebuilt with newer base images too. Otherwise it's skipped as "builds". The hub reads `image:` lines without evaluating variables, so `${REGISTRY}/app:1` only counts through the containers running it.

### New container

<img src="images/new-container.png" width="900" alt="The New container page: the Host row at the top with nas marked as suggested, Docker Hub search results for uptime-kuma on the left and settings on the right">

Admins can click **New container** on the Containers page to run an image without writing a compose file.

1. **Host.** Pick where it runs. Hosts are listed with their recent CPU and memory use, and the one with the most room is marked **★ suggested** and chosen for you. Pick the host first: the checks and suggestions below are for that host.
2. **Image.** Search Docker Hub (`nginx`, `uptime-kuma`) or type an image name such as `ghcr.io/home-assistant/home-assistant`. Pick a **Version (tag)**, or type it in the name (`...:stable`). Private images work once their login is saved under [Settings → Container registries](#private-registries).
3. **Settings.** Pick a **Name** and a **Restart** policy (`unless-stopped` by default). Add **Ports**, **Environment variables** and **Volumes**.
   - A host port another container on the host already uses is flagged, with **Use** *next free port*.
   - If `TZ` is UTC, the usual example value, it offers this computer's time zone.
   - A volume source can be a volume name (`data`), a host folder (`/srv/app`), or `./config` inside the stack's folder. The host's [network share volumes](#network-shares-smb-and-nfs) are listed: click one to mount it.
4. **Advanced** (optional):
   - **Networking**: network mode, networks to join or create, hostname, extra hosts and DNS servers.
   - **Labels**: for example Traefik's `traefik.enable=true`.
   - **Command & runtime**: command and entrypoint, working directory, user, init, read-only root filesystem, stop grace period and time zone.
   - **Resources**: memory and CPU limits, shared memory, devices (like `/dev/dri`) and NVIDIA GPUs.
   - **Health check**: the image's own, a custom command, or none.
   - **Security**: Linux capabilities, no-new-privileges, and privileged mode (it asks you to confirm).
   - **Logging**: cap the log size, for example 10 MB × 3 files.
   - **Env file**: `KEY=value` lines, saved as the stack's `.env`.
5. Check the **Compose file** preview. It's exactly what will be deployed.
6. Read the **Checks on** *host* panel, then click **Deploy to** *host*.

<img src="images/new-container-advanced.png" width="900" alt="The New container page with the Networking and Resources sections open: hostname homeassistant, a 2 GB memory limit and 2 CPUs">

The container runs as a one-service stack with the name you chose, so you can edit, redeploy or update it later from **Stacks**.

#### Paste a compose file

Many projects publish a `docker-compose.yml` snippet in their README. Click **Paste compose** at the top of the page (or **Paste it** under the search box) and paste it to fill in the form.

<img src="images/new-container-paste.png" width="900" alt="The Paste a compose file dialog with a Jellyfin compose file, a value for MEDIA_DIR, a summary of what it fills in and one warning">

- **Variables to fill in**: every `${VAR}` without a default. One left empty is flagged.
- **Changed for you**: every value TainerHub fills in or changes to fit the form, with what the file had, what it will be and why, and a box to change it. That includes variable defaults (`${TZ:-UTC}`), `latest` when no version is named, `unless-stopped` when no restart policy is set, names made valid, and limits converted to MB. Two are recommendations you can turn down with **Keep**: `TZ=Etc/UTC` becomes this computer's time zone, and a host port in use on the chosen host becomes the next free one.
- **Replace the examples**: sample values from the docs, such as `/path/to/config`, `PASSWORD=changeme` or `` Host(`<your-domain>`) ``, each with a box for your own value. Deployed as they are, Docker would create the example folder empty and the app would use the sample value.
  - For a volume, TainerHub recommends a folder. If the host's other containers follow a pattern (`/srv/appdata/sonarr/config`, `/srv/appdata/radarr/config`), it follows it (`/srv/appdata/prowlarr/config`). Otherwise it recommends the stack's own folder (`./config`), which moves with the stack. You can pick the other choice or type your own.
  - For a password, secret, token or key, **Generate** fills in a random 32-character value.
- **Several services**: pick the one to run, or click **Deploy all as a stack** to open the stack editor with the file as you pasted it.
- **What it can't fill in** is listed as a warning, never dropped silently: `depends_on`, `build:`, `env_file` (paste its lines under **Env file**), external volumes, ports published on one address only, Swarm `deploy` settings and other keys. If those matter, deploy the file as a stack.

**Fill the form** replaces what's in the form. Nothing is deployed until you click **Deploy**. The pasted file is read in your browser, and its values go through the same checks as values you type.

#### Checks before deploying

<img src="images/new-container-checks.png" width="900" alt="The Checks on nas panel: port 8096 in use by another container with a Use port 8098 button, a missing network with Create proxy with the stack and Leave it out buttons, a CPU limit above the host's 16 CPUs with a Use 16 CPUs button, and the checks that passed">

Once the settings are complete, TainerHub checks them against the host, and again as you change them. Nothing on the host changes. New stacks get the same checks.

| Check | What it looks for |
| --- | --- |
| Compose file | Docker Compose on the host accepts it. |
| Names | No stack, compose project or container on the host has the same name. |
| Ports | No other container on the host publishes the same host port. Containers on the host network can't be checked, so they're flagged. |
| Image | The tag exists, with a build for the host's CPU (amd64, arm64, …). |
| Networks and volumes | Ones marked `external: true` exist on the host. |
| Limits and hardware | CPU and memory limits fit the host; a GPU is set up for Docker. |
| Examples from the docs | Host folders and values that still look like samples (`/path/to/…`, `changeme`). Only variable names reach the hub, not their values. |
| Things it can't see | Host folders outside the stack's folder and devices such as `/dev/dri`, listed for you to check. |

- **Red** stops the deploy until it's fixed. **Yellow** is worth a look. **Green** passed.
- Where the fix is obvious, a button applies it: **Use port 8097**, **Use** *name***-2**, **Use 16 CPUs**, **Turn the GPU off**, or a tag with a build for the host's CPU (Docker Hub images). A line under the checks says what changed, with **Undo**.
- Where it can't guess, it asks: a missing network can be created with the stack or left out.
- Click **Check again** after changing something on the host.

Hosts with an older agent only get the compose file checked; update the agent for the rest.

## Stacks

<img src="images/stacks.png" width="900" alt="The Stacks page with stacks managed by TainerHub and projects started outside it">

A stack is a compose file that TainerHub deploys to one host and keeps track of. The page has two lists:

- **Managed by TainerHub**: stacks saved in TainerHub.
- **Started outside TainerHub**: compose projects TainerHub found running on your hosts. Manage their containers from the Containers page, or [take one over](#taking-over-projects-started-elsewhere).

Each row shows the host, when it was last deployed, who last edited it, how many containers are running, and its status. Badges:

- **changes not deployed**: the saved files differ from what's running.
- **N updates**: that many of its containers run an older image than the registry has (see [Image updates](#image-updates)). Update a managed stack with **Pull & redeploy**.
- **auto**: [automatic updates](#automatic-updates) are on.

Operators can click **Check for updates** to have every online host that runs a stack check for newer images now, as on the Containers page. When it's done it names the stacks that have newer images, and their badges update. Hover over the button to see when the hosts were last checked. A stack's page has the same button for its own host: it says how many of the stack's containers have a newer image, and marks each one with an **update** tag in its Containers list.

Services start in the order the compose file's `depends_on` gives, also after the host reboots: see [Start order](#start-order).

### Creating a stack

<img src="images/stack-editor.png" width="900" alt="The stack editor with compose.yaml and .env">

Admins: **Stacks → New stack**.

1. Paste your compose file into **compose.yaml**.
2. Add variables to **.env** if the file uses them.
3. Pick the **Host**. The one with the most room is marked **★ suggested**. Hosts that can't run stacks say "(stacks not set up)" or "(offline)".
4. Enter a **Name**: lowercase letters, digits, `-` and `_`, starting with a letter or digit, up to 63 characters.
5. Check the results of the [checks](#checks-before-deploying).
6. Click **Save & deploy**, or **Save without deploying**. Save & deploy waits until nothing red is left.

The compose file can be up to 256 KB and `.env` up to 64 KB. In the editor, the host's network share volumes are listed under the compose file: click one to add it.

### Other files: Dockerfiles, scripts, config

<img src="images/stack-files.png" width="900" alt="A stack with Dockerfile, entrypoint.sh and conf/keep.conf tabs; the Dockerfile builds on an image from a private registry">

A stack can carry more files, such as a `Dockerfile`, `entrypoint.sh` or `nginx.conf`. Click **Add file** next to the editor's tabs, type a name (folders are fine: `conf/nginx.conf`) or start from a template (**Dockerfile**, **entrypoint.sh**, **Empty file**). Each file gets a tab with **Rename**, **Delete** and an **Executable** box.

The files are saved with the stack and written next to `compose.yaml` on every deploy, so `build: .` and `./nginx.conf:/etc/nginx/nginx.conf:ro` work as usual. A file you delete from the stack is removed from the host on the next deploy; anything else in the folder, such as data, is never touched.

Limits: 30 files, 256 KB each and 2 MB together, text only. Names use letters, digits, `.`, `_` and `-`, at most 3 folders deep. `compose.yaml`, `.env` and names starting with `.tainerhub` are reserved.

### Building images

When a service has a `build:` section, **Deploy** runs `docker compose up -d --build`. **Pull & redeploy** also pulls newer base images (`docker compose build --pull`). The build log streams into the job drawer.

- Builds use Docker's classic builder: BuildKit-only syntax such as `RUN --mount=...` doesn't work.
- Private base images (`FROM ghcr.io/you/base`) use the logins under [Settings → Container registries](#private-registries).
- A public Git repository works as a build context: `build: https://github.com/org/repo.git#main`. Private repositories don't.
- Built images have no registry version to compare, so they never show an **update** badge. Use **Pull & redeploy** to rebuild on newer base images.

### Deploying and running stacks

On a stack's page, operators and admins have:

| Button | What it does |
| --- | --- |
| **Deploy** | Runs `docker compose up -d` with the saved files. |
| **Check for updates** | Has the stack's host check for newer images now. Containers with one get an **update** tag. |
| **Pull & redeploy** | Pulls newer images (and rebuilds), then recreates containers whose image changed. This is how you update a stack. |
| **Roll back** | Puts every service back on the images it ran before. See [Rolling back a stack](#rolling-back-a-stack). |
| **Restart**, **Stop**, **Start** | Act on the stack's containers. **Stop** also ends a restart loop. |
| **Down** | Runs `docker compose down`: stops and removes the stack's containers. |

The `…` menu on the Stacks list has the same actions, except **Roll back**.

<img src="images/stack-deploy.png" width="900" alt="Pull &amp; redeploy output streaming live in a drawer below the stack">

Output streams into a drawer at the bottom of the screen. A deploy keeps running if you close the drawer or the tab; click **View progress** to reopen it. The result goes into the audit log.

The agent writes the stack's files to `/opt/tainerhub/stacks/<name>/` on the host and runs the `docker compose` that ships in the agent image. Relative paths such as `./data` point into that folder.

### Start order

To start a stack's services in a set order, use compose's `depends_on`. With `condition: service_healthy` a service waits until the one it depends on passes its health check; with `service_completed_successfully` it waits for a one-off job (a database migration, say) to finish. `network_mode: "service:vpn"` also makes a service wait for `vpn`.

```yaml
services:
  vpn:
    image: qmcgaw/gluetun
    healthcheck:
      test: ["CMD", "wget", "-qO-", "https://ipinfo.io"]
      interval: 30s
  radarr:
    image: lscr.io/linuxserver/radarr
    network_mode: "service:vpn"
    depends_on:
      vpn:
        condition: service_healthy
```

**Deploy**, **Pull & redeploy**, **Start** and **Restart** follow this order. A stack with one shows it under **Start order** on its page.

**After the host or Docker restarts**, Docker brings containers back by their `restart:` policy all at once, ignoring `depends_on`. So when the agent starts, it goes through each stack TainerHub manages in that order: it waits up to 5 minutes for what each container depends on to be ready, then restarts any container that came up before that. Only containers started in the same boot are touched, so updating or restarting just the agent changes nothing. What it did shows as a **Stack activity** [alert](#alerts), including a dependency that never got ready. Compose projects started outside TainerHub are left alone.

### Editing a stack

Admins, and the user who created the stack, see `compose.yaml`, `.env` and the other files on the stack's page, one tab each.

- **Save** keeps your changes without deploying. The stack then shows **changes not deployed**.
- **Save & deploy** saves and deploys.
- **Discard** throws away unsaved changes.

Every deploy checks the file with `docker compose config` first, so an invalid file never replaces a working one. If two admins edit the same stack at once, the second save is refused instead of overwriting the first.

Other users can't see the stack's files: only admins and whoever created the stack can. They often hold passwords, and a compose file can mount the host's disks or run privileged containers, so writing one amounts to root on the host. That's why only admins can edit any stack freely; power users and operators edit the stacks they created, and their deploys are [checked](#what-a-power-users-stack-may-do).

### Renaming a stack

Admins, and the user who created the stack: click **Rename…** at the top of the stack's page, or in its **⋯** menu on the Stacks page. Type the new name; TainerHub checks the host and shows what will happen, or what's in the way. Tick that you understand the containers stop and start again, then **Rename**.

A stack's name is its compose project name on the host. Docker names the stack's containers (`<name>-web-1`), its network (`<name>_default`) and its named volumes (`<name>_data`) after it, and its folder is `/opt/tainerhub/stacks/<name>/`. Starting the same file under a new name would give it new, empty volumes, so a rename runs a job:

1. Stops the stack. **It's down from here** until step 5, longer the more data its volumes hold.
2. Copies each volume named after the stack to the new name (`shop_data` to `store_data`), on the same host, keeping owners and permissions.
3. Removes the old containers and network. **The old volumes stay on the host** as a backup: delete them on the Resources page once you're happy. A new stack given the old name would use them again.
4. Renames the stack's folder, with any data kept there (such as `./data`).
5. Starts the stack under the new name.

If a step fails, TainerHub undoes the ones before it and starts the stack under its old name again; the job's output says what happened. Renames are written to the audit log as `stack.rename`.

- **Volumes not named after the stack** (external ones, or ones with a fixed `name:`) are used as they are. **Volumes on NFS, CIFS or a bind** are created again under the new name with the same settings, so their data stays where it is.
- **A project you took over** names its volumes and networks in its file (`name: root_data`), so a rename keeps using them under those names and copies nothing. Compose notes in the output that such a volume "was created for project" the old name; that's harmless. So is an old `name:` at the top of the file: TainerHub always runs the stack under the name it shows.
- **What stays with the stack:** automatic updates, rollback points (its images kept for rollback are retagged), its owner and its move history. Its page keeps the same address.
- **What changes:** the containers' names, so anything outside the stack that reaches them by name needs changing, and their history charts start again. Services that build their image are built again under the new name.

A rename can't start when the host already has a stack, project, folder with files or volume of the new name, the stack hasn't been deployed or is rolled back (return it to the latest images first), its compose file names its folder by its full path (use `./…`), or there isn't the disk space for the copies. The host's agent must be up to date.

### Rolling back a stack

Right before every deploy, Pull & redeploy, automatic update and rollback, TainerHub records which image each service runs. That's a rollback point; each stack keeps its last 5. Nothing is recorded while the stack isn't running.

<img src="images/rollback-preview.png" width="900" alt="The Roll back preview: for each service, the image it runs now and the image it goes back to, with when the point was recorded">

**Roll back** (operators and admins) shows a preview: for each service, the image it runs **Now** and **After the rollback**, and when the point was recorded. Confirming runs a job:

1. The agent checks that every old image is still on the host. If one is gone, nothing changes.
2. It pins each service to its old image and runs `docker compose up -d`. Nothing is pulled or built, and the stack's files don't change.

<img src="images/stack-rolled-back.png" width="900" alt="A rolled-back stack: the Rolled back badge and a banner saying which images it runs, with Return to latest">

The stack then shows **rolled back** and a banner saying which images it runs. **Restart**, **Stop**, **Start** and **Down** keep using the old images. **Return to latest** runs **Pull & redeploy**, and any successful deploy removes the pin. Rolling back again undoes the rollback. Each rollback is written to the audit log as `stack.rolled_back`.

- **Old images are kept** for the newest rollback point, tagged `tainerhub-rollback/<stack>:<service>`. TainerHub's prunes leave them alone, and Resources shows them as **kept for rollback of** *stack*. A `docker image prune -a` run outside TainerHub can still remove them; the rollback then fails and changes nothing.
- **Only images go back.** If the compose file changed since the point, the rest of the new file stays (the preview warns you). Data the new version changed, such as a database migration, isn't rolled back.
- Moving a stack to another host clears its rollback points. Renaming keeps them.

### Deleting a stack

Admins: open the stack and click **Delete…** at the bottom. Type the stack's name to confirm, then choose:

- **Delete stack**: runs `docker compose down` and removes the files TainerHub wrote. Tick **Also delete its named volumes** to delete those too; their data is gone for good. Other data in the stack's folder stays.
- **Remove from TainerHub only**: forgets the stack without touching the host. Use this for a host that no longer exists.

### Moving a stack to another host

Admins: open the stack and click **Move…** under **Move to another host**. Pick the host: each one shows its CPU and memory now and after the move, and the one with the most room is suggested. TainerHub checks both hosts and shows what will happen, or what's in the way. Then it:

1. Pulls the stack's images on the new host while the stack still runs. An image without a build for that host's CPU stops the move here.
2. Stops the stack on the old host. **It's down from here**; the dialog estimates for how long.
3. Copies its named volumes and its folder (`/opt/tainerhub/stacks/<name>/`) to the new host through the hub, keeping owners and permissions.
4. Deploys it on the new host and waits until every container that ran before is running and healthy. Services that build their image are built here.
5. Makes the new host the stack's host and removes the old containers. **The old data stays on the old host** as a backup, with **Delete old copy** on the stack's page.

If a step from 2 on fails, TainerHub removes what reached the new host and starts the stack on the old one again. Moves are written to the audit log. The note about a failed or interrupted move stays on the stack or container until you click **Dismiss** (once any partial copy is deleted).

Not copied:

- **Folders outside the stack's folder** (such as `/srv/media:/media`). The dialog lists them; confirm that the new host has its own copy.
- **External volumes** and **volumes on NFS, CIFS or a bind**: the new host needs its own. Create the same [network share volume](#network-shares-smb-and-nfs) there first.

A move can't start when the new host already has a stack, project, folder or volume of that name, a published port is taken there, or there isn't enough disk space. Deploy saved changes before moving. If the hub restarts during a move, the move stops and the stack's page says what to do (start the stack on the old host, and **Delete partial copy**).

### Taking over projects started elsewhere

To bring a project from **Started outside TainerHub** under TainerHub's control, admins click **Manage in TainerHub** next to it. A new stack opens with the same name and host, and TainerHub reads the project's own files from the folder it was started in:

- Its compose files are merged into one, with **relative paths made absolute** (`./data` becomes `/home/you/apps/app/data`), so bind mounts keep pointing at the data where it is.
- Variables stay as `${...}`, and its `.env` is filled in.
- Files named by `env_file:` are copied into the stack's folder.

Then click **Save & deploy**. When the file matches what runs, the containers keep running as they are.

**Its name** is the project name Docker already uses, so its containers, networks and volumes (`<name>_data`) stay its own. Unless a project is given a name (`name:` in its file, or `-p`), compose names it after the folder its file is in: one started from `/root/compose.yml` is called `root`. To give it a better one, change **Name** before you deploy. TainerHub takes the project over under its own name, then [renames it](#renaming-a-stack) in the same job, with its data: its containers stop and start again under the new name. If the rename fails, the stack is taken over under its own name, and you can try again with **Rename…**.

The file is compose's own tidied-up version, without comments. You can edit it, click **Read again**, or paste your own. If you paste your own, relative paths such as `./data` point into `/opt/tainerhub/stacks/<name>/`, so **move that data there first**.

While you edit, a **takeover check** lists what would change:

- **Folders that would move**, with the `cp -a` command to copy the data across.
- **Volumes that would be swapped** for new empty ones.
- **Services missing from the file**, whose containers would be removed.
- **Several compose files** that must be merged into the one you paste.
- **Variables that aren't set**: only the stack's `.env` is used, not your shell's.
- **Services that build their image**: add the Dockerfile with **Add file** first.
- **Problems that stop the deploy.**

**Save & deploy** stays off until nothing blocks and you tick that you've dealt with the rest. If you save without deploying, the stack's page shows the check with **Deploy and take over**.

You can't create a stack with the name of a project already running on that host; use **Manage in TainerHub** instead. TainerHub's own compose project can't be taken over, and no stack can take its name.

### Routing containers through a VPN

For the whole setup with a NAS (shares, VPN key, gluetun and the download apps, in order), follow the [download stack guide](media-stack.md).

To send some containers' internet traffic through a VPN provider, deploy them as **one stack** with a VPN gateway container, [gluetun](https://github.com/qdm12/gluetun), and run the apps in its network with `network_mode: "service:gluetun"`. It works with any [provider gluetun supports](https://github.com/qdm12/gluetun-wiki/tree/main/setup/providers).

- **Internet traffic** from the apps leaves only through the tunnel. If the tunnel drops, they have no internet rather than going out unprotected.
- **LAN access stays.** The apps' ports are published on gluetun, so you reach them at the host's address as before.

`compose.yaml` (one service per app, all with the same `network_mode`):

```yaml
services:
  gluetun:
    image: qmcgaw/gluetun:v3
    cap_add: [NET_ADMIN]
    devices:
      - /dev/net/tun:/dev/net/tun
    environment:
      VPN_SERVICE_PROVIDER: ${VPN_PROVIDER}
      VPN_TYPE: wireguard
      WIREGUARD_PRIVATE_KEY: ${WIREGUARD_PRIVATE_KEY}
      SERVER_COUNTRIES: ${VPN_COUNTRY}
      FIREWALL_OUTBOUND_SUBNETS: ${LAN_SUBNETS}
      TZ: ${TZ:-UTC}
    ports:
      - "8080:8080"   # app's web UI: every app's ports go here, on the gateway
    restart: unless-stopped

  app:
    image: example/app:latest
    network_mode: "service:gluetun"
    depends_on:
      gluetun:
        condition: service_healthy   # start once the tunnel is up
    restart: unless-stopped
```

`.env`:

```dotenv
# Your provider as gluetun spells it, e.g. mullvad or protonvpn
VPN_PROVIDER=<your provider>
WIREGUARD_PRIVATE_KEY=<your WireGuard private key>
VPN_COUNTRY=<a country, e.g. Netherlands>
# Your LAN range(s) in CIDR form, comma-separated: the apps can reach these
# directly, and devices on them can open the apps' web UIs.
LAN_SUBNETS=<your LAN range, e.g. 192.168.1.0/24>
```

The checks warn while a value still looks like a placeholder.

- **Credentials.** Get the WireGuard key from your provider; some providers also need `WIREGUARD_ADDRESSES`. Your provider's page in gluetun's wiki lists what it needs, and [step 2 of the download stack guide](media-stack.md#step-2-get-the-vpn-credentials) explains where to find it. For OpenVPN, set `VPN_TYPE: openvpn` with `OPENVPN_USER` and `OPENVPN_PASSWORD`. The `.env` is readable by admins only and stored in plain text in the hub's database (see [Security](security.md)).
- **Ports.** Publish every app's port on `gluetun`. An app with its own `ports:` won't start, and the checks block it. On the Containers page the apps show **via gluetun**.
- **Other subnets.** A device on another subnet, VLAN or VPN needs its range in `LAN_SUBNETS`, or the page times out.
- **Server list.** If gluetun tries server after server and every health check times out, give it a fresh server list: see [step 3 of the download stack guide](media-stack.md#step-3-give-gluetun-a-fresh-server-list).
- **LAN names.** gluetun answers DNS over the VPN, so names like `nas.lan` don't resolve. Use LAN IP addresses.
- **Other containers** reach the apps at the host's address and published port, or as `gluetun:<port>` from a container on a shared Docker network.
- **Your NAS.** Create a [network share volume](#network-shares-smb-and-nfs) on the host (say `media`), then mount it in each app and declare it external. The host mounts the share, so it's reached over your LAN, not the VPN. Use the same path (`/data`) in every app.

  ```yaml
  services:
    app:
      volumes:
        - media:/data
  volumes:
    media:
      external: true
  ```

- **Check it.** Open a **Terminal** in an app and look up its public address (for example `wget -qO- https://ipinfo.io/ip`). It should be a VPN address.

Keep the gateway and the apps in one stack, so **Pull & redeploy**, automatic updates, rollback and moves recreate them together. Restarting gluetun on its own cuts the apps off until they're restarted too, which is why TainerHub warns first.

## Resources

<img src="images/resources.png" width="900" alt="The Resources page on the Volumes tab, listing each volume's host, stack, driver and the containers that use it">

Images, volumes and networks on your online hosts, in three tabs. Pick a host or **All hosts**, and filter by name.

- **Images**: tag, host, size, created date and **Used by**. The summary shows the total on disk and how much is unused.
  - Operators can **Pull image** (for example `nginx:1.27`) onto a host, pull a tag again to update it, and remove unused images.
  - Images kept so a stack can [roll back](#rolling-back-a-stack) show **kept for rollback of** *stack*. Only an admin can remove one, after a warning.
- **Volumes**: name and the folder where its files live on the host, the stack, the driver, and **Used by**. A volume that mounts a network share shows where from, like **SMB //192.168.1.10/media** or **NFS nas:/volume1/media**. Only admins can delete volumes, and only unused ones. Deleting a volume deletes its data; deleting a network share volume only forgets the share, and the files stay on the NAS.
- **Networks**: driver, scope and **Used by**. Operators can remove unused networks; Docker's built-in ones can't be removed.

### Prune

The **Prune** menu cleans up one host, or all of them at once. Options are grouped under **On all hosts** (with more than one host online) and **On** *host*, each with a line saying what it removes and what stays. You confirm each prune, and the result says how much was removed and freed.

| Tab | Option | Removes | Who |
| --- | --- | --- | --- |
| Images | **Dangling images** | Untagged leftovers from rebuilds and newer pulls. | Operators |
| Images | **All unused images** | Every image no container uses, except those kept for a rollback. | Operators |
| Images | **Build cache** | What `docker build` keeps to speed up the next build. It shows how much it frees before you confirm. Images and volumes stay. | Operators |
| Volumes | **Anonymous volumes** | Unnamed volumes no container uses: the ones with a 64-character random name, including old ones `docker volume prune` skips. Their data is deleted. | Admins |
| Volumes | **All unused volumes** | Every volume no container uses, named ones too. Their data is deleted. | Admins |
| Networks | **Unused networks** | Networks no container is attached to. | Operators |

**On all hosts** prunes every online host at the same time and then lists how it went on each: one that fails doesn't stop the others. The dialog names any offline hosts, which are left out. **Build cache** shows how much it frees on each host. Each host's prune is its own entry in the audit log.

Both volume options, on one host or all of them, delete only what their dialog showed. TainerHub reads each host's volumes, lists the named ones by name and counts the anonymous ones, and asks you to tick that the named ones' data is deleted for good. A host whose volumes it can't read is left out. When you confirm, it looks at each listed volume again and keeps one that is in use by now or was created again since, and says why. A volume that became unused after the dialog opened isn't touched. Volumes of stopped containers count as in use. The audit log names every volume deleted.

[Network share volumes](#network-shares-smb-and-nfs) are never pruned: they take no space on the host. Delete one from its row when you no longer need it.

If Docker refuses to remove an image during **All unused images**, the result names it and gives Docker's reason.

#### Automatic prune

Automatic prune is off until an admin with every host turns it on under **Settings → Automatic prune**. It runs the same prunes as the menu above on a schedule, so the same things stay: images kept for a stack's rollback (`tainerhub-rollback/…`), network share volumes, and anything a container uses.

- **When.** **Days**, a **Start time**, a **Time zone** and how long to keep starting hosts (1 hour by default), like the [automatic update](#automatic-updates) window. The default is Sundays at 04:00. **Run now** runs the saved choice straight away, even while it's off.
- **Hosts.** **All hosts**, including hosts added later, or **Only some hosts**.
- **What to prune.** Each is a checkbox:

| Option | Removes | Default |
| --- | --- | --- |
| **Images** | **dangling only** (untagged leftovers), **all unused**, or **leave them** | dangling only |
| **Build cache** | what `docker build` keeps | on |
| **Unused networks** | networks no container is attached to | on |
| **Stopped containers** older than *N* days | standalone containers that stopped (or were created and never started) more than *N* days ago (30 by default). Containers of a compose project and TainerHub's own stay, and so do their volumes. Needs an agent from this version or later; an older one reports that it needs an update. | off |
| **Unused anonymous volumes** | unnamed volumes no container uses. **Their data is deleted.** Named volumes and network shares stay. Turning it on asks you to confirm. | off |

A run prunes each host in this order: stopped containers, images, networks, build cache, volumes. It works on up to four hosts at once and skips:

- hosts that are offline,
- a host while a job runs there (a deploy, a rollback, a move). If one starts in the middle, the rest is left for the next run,
- everything while [automatic updates](#automatic-updates) are running: the run waits for them to finish, and skips the hosts if they're still going when its time is up.

**Results.** The card's **Last run** lists each host with what it freed, or why it failed or was skipped; the last run is kept across hub restarts. On the Resources page, picking a host shows a line with its schedule and its last result (operators and up). Each pruned host is written to the [audit log](#audit-log) (action `prune.auto`, actor `automatic prune`) with the space freed, and raises a **Container activity** [alert](#alerts) ("Automatic prune freed 1.2 GB on alpha", or that it failed and why). Saving the settings is logged as `prune.auto_settings` and **Run now** as `prune.auto_run`. Saving and **Run now** need a [recent sign-in](#the-fresh-sign-in-rule).

### Network shares (SMB and NFS)

For a full example (a download stack using a NAS share), see the [download stack guide](media-stack.md).

Admins can mount a share from a NAS as a Docker volume, so containers read and write the NAS's files directly. Several containers can use the same volume.

On the **Volumes** tab, click **New network share**:

1. Pick the **host**. The volume lives on that host; make one on each host that needs the share.
2. Pick **SMB / CIFS** (Windows, Synology, QNAP, TrueNAS, Unraid) or **NFS**.
3. Enter the **Server** (an IP address is safest) and the **Share** (`media`, or a folder in it: `media/movies`), or the NFS **Export path** (`/volume1/media`). You can also paste the whole address.
4. For SMB, enter the NAS user's **Username** and **Password** (leave both empty for guest), and **Files owned by UID / GID**: set these to the PUID and PGID your containers run as (`1000` for most linuxserver.io images), or the apps can read but not write. **File mode**, **Folder mode** and **SMB version** (3.0 by default) are optional.
5. Name the **volume** (say `media`) and click **Test and create**.

TainerHub checks that the server answers, creates the volume, and mounts it once in a short-lived container to list the share. For SMB it also writes and removes a test file as your UID. If the share mounts but can't be written to, the volume is kept and the form says so (usually the NAS user has read-only access). If anything else fails, the volume is removed and you see why: a wrong password, a share the NAS doesn't have, an SMB version it doesn't speak, a server the host can't reach, or missing mount tools.

**Mount tools.** The host needs `cifs-utils` for SMB or `nfs-common` (`nfs-utils` on Fedora and RHEL) for NFS. Click **install it on** *host* under the form, or **Install cifs-utils on** *host* **and try again** after a failed mount. TainerHub installs it with the host's package manager and records it in the audit log. Or run `sudo apt install cifs-utils` yourself.

**Using it.** In **New container**, click the share under **Volumes**. In a stack, use it as an external volume (the stack editor adds this for you when you click the share):

```yaml
services:
  app:
    volumes:
      - media:/data
volumes:
  media:
    external: true
```

**Limits.** The username, share and password can't contain commas or quotes. NFS v3 shares are mounted with `nolock`. Moving a container or stack doesn't copy a share volume: create it on the new host first. Docker keeps the password on the host: see [Security](security.md#network-share-passwords).

## Hosts

<img src="images/hosts.png" width="900" alt="The Hosts page: the update card with TainerHub's version, Docker Engine, Operating system and Container stats sections, and Add host">

One card per server, with the [update card](#update-card) above them for admins. A host card shows:

- the name and whether it's connected (click the name to see its containers),
- its address, operating system and CPU type,
- a ring with the share of running containers, and the running, stopped and unhealthy counts (click to see them),
- **N ports in use** (see below),
- CPU cores, memory and Docker version,
- bars for CPU and memory use (averaged over the last 15 minutes) and the disk where stacks are kept,
- **Network**: what the server is receiving (↓) and sending (↑) right now, for example **↓ 1.2 MB/s in · ↑ 340 KB/s out** (see [Host network figures](#host-network-figures)),
- **Last 2 days**: small charts of CPU, memory, disk use and network (received in green, sent in blue). **History** opens the full [charts](#history-charts),
- **Stacks unavailable** with the reason, if the agent can't run stacks.

<img src="images/hosts-cards.png" width="900" alt="Host cards for nas, pi and server-1, each with running and stopped counts, ports in use, cores, memory, Docker version and bars for CPU, memory and disk use">

An offline host says **Agent offline. Check docker logs tainerhub-agent on this host.**

Admins with every host have **Add host** (see [Getting started](getting-started.md#4-add-your-other-servers)) and a `…` menu on each card:

- **Rename**: changes how the host is shown in TainerHub only.
- **New join token**: a fresh one-hour, one-time install command, for example if the first one expired.
- **Remove host**: disconnects the agent and stops its certificate working. Containers keep running, but the host's stacks are deleted from TainerHub. To add it back, create the host again and re-run the agent.

Adding a host and making a join token need a [recent sign-in](#the-fresh-sign-in-rule).

### Host network figures

The network figures add up the server's own network interfaces, such as `eth0`, `enp3s0` or `wlan0`. Traffic that doesn't cross the wire is left out, and so is anything that would count the same bytes twice:

- loopback (`lo`),
- containers' and VMs' ends (`veth…`, `tap…`, `vnet…`) and Docker's, libvirt's and Kubernetes' bridges (`docker0`, `br-…`, `virbr…`, `cni…`). A container's traffic to the outside is counted once, on the physical interface,
- bridges and bonds (`br0`, `vmbr0`, `bond0`). Their member interfaces are counted instead,
- VPNs and tunnels (`wg0`, `tailscale0`, `tun0`, `zt…`, `vxlan…`). Their traffic is counted, wrapped, on the interface that carries it.

The figure is the average since the agent's previous reading: about 10 seconds while someone has TainerHub open, 5 minutes otherwise. An interface that was just recreated is skipped for one reading, so it doesn't show a false spike.

The agent runs in its own container, which has its own network, so it reads the host's counters, in `/proc/1/net/dev`, through a read-only mount of the host's `/proc`. New installs have it. On an older install the card says **needs the /proc mount**. Admins see **Add it** beside that: it checks that the server's Docker allows the mount (if not, nothing changes and it says so), adds the mount in a `compose.override.yml` next to the agent's compose file and restarts only the agent, putting the file back if the agent doesn't start with it, the same way **Turn on lighter stats** adds the cgroup mount (both can share that file). The figures appear a reading or two after the agent is back. Updating the agent from the update card adds it too: those rows say **also adds a read-only network mount**, and if the agent doesn't start with the mount the update goes ahead without it. See [Getting started](getting-started.md#7-add-the-read-only-mounts-older-installs).

If that file is already there and TainerHub didn't write it, TainerHub leaves it alone: add this line under the agent's `volumes:` in its compose file yourself and run `docker compose up -d`:

```yaml
      - /proc:/host/proc:ro
```

TainerHub used to mount only that one file (`/proc/1/net/dev:/host/proc/net/dev:ro`). Current Docker refuses that on most Linux servers, and an agent given it never starts; see [Troubleshooting](troubleshooting.md#a-host-shows-agent-offline). The agent still reads it where it works.

Agents from before this version show no network row at all until they're updated. An agent that uses `network_mode: host`, or runs outside a container, needs no mount.

### Host hardware

Each host's card says whether it's a physical machine, a virtual machine (naming the hypervisor or cloud where the firmware says) or an LXC/OpenVZ container, and lists its machine, processor and graphics. The agent reads this once when it starts, from files any program on the server can read (`/proc/cpuinfo`, `/sys/class/dmi/id`, the PCI devices in `/sys/bus/pci`). It changes nothing and needs no new mount. Telling LXC apart uses the `/proc` mount above; without it an LXC container shows as physical.

Graphics cards are named where their driver names them (NVIDIA's own driver, some AMD cards), and otherwise by maker and driver. A VM's emulated display isn't listed.

**Memory type and speed (opt-in).** These come from the firmware's memory tables, which Docker hides from containers. TainerHub never adds the mount they need, because Docker refuses to start a container whose mount source is missing, and some servers don't have the folder (some LXC containers, rootless Docker, WSL). On a physical server where `ls /sys/firmware/dmi/tables` lists `DMI`, you can add this under the agent's `volumes:` and run `docker compose up -d`:

```yaml
      - /sys/firmware:/host/sys/firmware:ro
```

If the agent doesn't come back, remove the line and run `docker compose up -d` again. VMs and containers don't show memory type even with the mount, since their tables describe no real modules.

### Container network figures

Each container's **Network** in its [details panel](#details-panel) and [history](#history-charts) is what it received (↓) and sent (↑) per second over its own network interfaces, counted the same way as the host's: loopback and tunnels are left out, so a VPN container such as gluetun counts the encrypted traffic on its `eth0` once.

- **Containers that share a network** (`network_mode: "service:gluetun"`) all show that network's totals, not their own share of it. The panel says so on each of them and on the container whose network they use.
- **A container on the host's network** (`network_mode: host`) has no figures of its own. Its traffic is in the host's figures.
- **No figures** on a running container means the agent can't see them: the host lacks the read-only `/proc` mount (see [Host network figures](#host-network-figures)), the agent is older than this feature, or the container only just started.

The agent reads each container's counters from the kernel through the same read-only mount, one small file per container per reading. It adds no mount, sends nothing through Docker except one lookup when a container starts, and doesn't touch the container's traffic. Anything it can't read shows as no figures; it never stops the agent.

### Ports on a host

<img src="images/host-ports.png" width="900" alt="The Ports on server-1 dialog: an Is a port free? box and the host ports in use, each with the container holding it and the addresses it's bound to">

Click **N ports in use** on a host card, or beside the **Host:** chip on the Containers page, to open **Ports on** *host*. It lists every host port the host's running containers publish: the port and protocol, the container and its port, and the address it's bound to (**all addresses**, or one address marked **this host only**).

Type a number in **Is a port free?** to check it: it says which container uses it and the next free port. Stopped containers' ports count as free until they start again. Containers on the host's network are named at the bottom, since they can listen on any port without publishing it.

### Update card

Admins see this card at the top of the Hosts page. Admins limited to some hosts see their own hosts and can't update TainerHub itself. It also shows a line about [automatic updates](#automatic-updates), with a link to Settings.

#### TainerHub updates

The running version, the latest published version and its description, and when the hub last asked GitHub. It asks every 15 minutes; **Check now** asks right away. When servers are behind, each one is listed with **Update**, and **Update everything** updates them all, the hub's server last.

A server is also listed when one of TainerHub's own containers on it has a newer image (the UPDATE badge), even if TainerHub itself is the latest version: a new `postgres:17-alpine` for the hub's database, say. Its row says which containers, and **Update** pulls the newer images and recreates only those, from TainerHub's compose file, so they keep their volume, network and settings. While the database restarts, TainerHub stops answering for a few seconds and then reconnects on its own. See [Keep TainerHub up to date](getting-started.md#6-keep-tainerhub-up-to-date).

#### Docker Engine

Each host's Docker version next to the latest Docker Engine release. Hosts can only install what their package repository offers, which often lags behind Docker's release, so each host is marked by what its repository offered when TainerHub last asked:

| Status | Meaning | Button |
| --- | --- | --- |
| **29.10.1 available** | The repository has a newer version. | **Update Docker…** |
| **up to date** · "29.10.1 released, not in apt yet" | Docker released it, but the repository doesn't have it yet. | **Check…** |
| "29.10.1 released; check what this server's repository offers" | TainerHub hasn't asked this host's repository yet, or can't. | **Check…** |
| **up to date** | Nothing newer. | **Check…** |
| **repository off** | No repository on the server offers Docker, usually after an OS release upgrade turned Docker's source off. | **Check…** |

**Update Docker…** or **Check…** opens a dialog that:

1. Asks the server how Docker is installed and what its repository offers. This can take a minute.
2. Shows the version now and after, and how it will upgrade. TainerHub can upgrade Docker installed from Docker's own `apt` or `dnf` repositories on servers with systemd. For anything else it explains why not and, when it can, shows the command to run yourself. For **repository off**, it shows the command that turns Docker's source back on.
3. Warns that **Docker restarts, so every container on that server stops and starts again**, usually within a minute. Containers without a restart policy stay stopped. On the hub's server, TainerHub is away for a minute or two.
4. Runs only after you tick "I understand…" and click **Update Docker on** *host*.

The upgrade runs outside Docker and logs to `/var/log/tainerhub-docker-upgrade.log` on the server. TainerHub remembers each repository's answer for 12 hours.

**Check all** asks every online server's repository what it offers, all at once, and updates each server's status as its answer comes in. It installs nothing.

##### Update all, one at a time

With more than one server, **Update all, one at a time…** updates Docker on several servers in a row. The dialog lists the online servers that may have an update, ticked, in the order they'll go; servers known to be up to date, or whose Docker repository is off, are left out. It asks for the same "I understand…" as one server, and whether to also stop when containers don't come back (below).

For each server in turn, TainerHub:

1. Asks the server's repository what it offers. A server with nothing newer is marked **up to date** and left alone; one TainerHub can't upgrade (or that's offline) is **skipped**, with the reason.
2. Updates Docker there. Every container on that server restarts; the other servers keep running.
3. Waits for the server's Docker to come back on the new version, then for the containers that were running to run again. It moves on once they all have, or once nothing more has come back for 30 seconds (3 minutes at most). Containers that didn't come back, such as ones with `restart: no`, are listed as **not running again**.

It stops, and leaves the remaining servers alone, if a server's update fails or its Docker isn't back on the new version within 10 minutes. With **Also stop if a container that was running isn't running again** ticked (the default), it also stops when any container on the server it just did didn't come back, so you can look before the next server is touched. The panel says why it stopped. **Stop after this server** stops it yourself, once the server it's on is done: stopping partway through an install could leave a server broken.

The hub runs it, so it carries on if you close the page or your phone locks; the Docker Engine section shows its progress, and how it went until you dismiss it. The hub's own server always goes last: TainerHub restarts with it, and the result for that server appears once it's back and reports its new Docker version. Only one run goes at a time, Docker or OS; while it runs, the single-server **Update Docker…** and **Install updates…** buttons are off. Each server's update is in the audit log as `host.docker_upgrade`, the run as `host.docker_upgrade_all`, and a stop as `host.upgrade_all_stop`.

#### Operating system

The OS package updates each host's package manager (`apt`, `dnf` or `yum`) would install. Click **Check** on a host, or **Check all**: the host refreshes its package lists and simulates an upgrade, without installing anything. Each host then shows:

- **N updates**, and how many are **security** updates. **Packages** lists each one with its old and new version.
- **reboot needed** when the server asks for a reboot. Hover to see which packages asked.
- **couldn't refresh** when refreshing the package lists failed (for example, a repository the server can't reach). The list may be out of date.
- **installing** while updates install, and a red line if the last install failed.

TainerHub doesn't check on its own; answers last until the next check or a hub restart.

**Install updates…** installs everything the check found, after checking again. It keeps config files you've changed, logs to `/var/log/tainerhub-os-upgrade.log` on the server, and checks again when it's done.

- **Containers keep running**, unless the updates include Docker or containerd. Then the dialog warns that every container restarts and asks you to tick "I understand…".
- **Installing doesn't reboot.** A new kernel takes effect after a reboot: use **Reboot…** (below), or reboot the server yourself.
- It needs systemd on the server. TainerHub installs only when you ask, so `unattended-upgrades` is still a good idea for routine security updates.

##### Reboot

**Reboot…** on a server's row reboots it, through its systemd, a few seconds after you confirm. It's highlighted when the server asks for a reboot (**reboot needed**). The dialog warns that **every container on the server stops**: ones with a restart policy start again when Docker is back, ones with `restart: no` stay stopped. On the hub's own server, TainerHub is away until it's back.

The row then shows **rebooting**, and **back after reboot** once the server's agent connects again (a new agent process: a network blip doesn't count). TainerHub then checks its OS updates again, which clears **reboot needed**. If it isn't back within 15 minutes, the row says so. The server refuses while TainerHub is installing updates or upgrading Docker there. Reboots are in the audit log as `host.reboot`. It needs systemd, and an agent from this version or later.

##### Update all, one at a time

With more than one server, **Update all, one at a time…** installs the updates on several servers in a row, like [Docker's](#update-all-one-at-a-time). The dialog lists the online servers with updates TainerHub can install, and ones not checked yet; servers that are up to date, can't install (no systemd), couldn't refresh their package lists or are installing already are left out. For each server in turn, TainerHub checks it again (one that's up to date is left alone), installs, waits for the install to finish, and, where the updates include Docker, waits for the containers that were running to run again.

It stops, leaving the rest alone, if a server's install fails (the package manager exits with an error), hasn't finished within 45 minutes, or, when ticked, leaves containers that were running stopped. **Stop after this server** stops it once the server it's on has finished. With **Reboot servers that ask for it after their updates** ticked (off by default), each server that asks for a reboot after its install reboots, and TainerHub waits for it to be back (15 minutes at most, or the run stops) and for its containers, before moving on. Without it, or on the hub's own server, nothing reboots: those servers are marked **reboot needed**. The hub's own server goes last. Each install is in the audit log as `host.os_upgrade`, and the run as `host.os_upgrade_all`.

#### Container stats

Where each host's CPU and memory figures come from:

| Badge | Meaning | Button |
| --- | --- | --- |
| **lighter stats** | The agent reads the kernel's cgroup files. Cheapest for the server. | **Use Docker instead** |
| **from Docker (your choice)** | An admin switched this host to Docker's stats. | **Use lighter stats** |
| **from Docker** | The agent doesn't have the cgroup mount. | **Turn on lighter stats** |

Switching takes effect at once and survives restarts. Use **Use Docker instead** if the lighter figures ever look wrong. **Turn on lighter stats** adds the missing mount; see [Getting started](getting-started.md#7-add-the-read-only-mounts-older-installs).

Agents sample stats every 10 seconds while someone has TainerHub open, and once a minute otherwise.

## History charts

TainerHub keeps a history of each host's and container's use and draws it as charts: on each host card (**History**) and in a container's [details panel](#details-panel).

- **Hosts**: CPU (share of all cores), memory in use, space used on the disk with the stacks folder (a dashed line marks the disk's size), and **Network**: received (green) and sent (blue) per second, on one scale. The scale fits the averages, so one short burst doesn't flatten the lines. The tooltip gives both figures and, for longer periods, their peaks. See [Host network figures](#host-network-figures).
- **Containers**: CPU (share of the host's cores, as [elsewhere](#how-container-cpu-is-shown); the tooltip adds the cores busy), memory, storage (what it wrote, its volumes and folders), and **Network** once its agent measures it (see [Container network figures](#container-network-figures)). A dashed line marks a memory limit when the container is close to it.

Pick **2 days** (a point every 5 minutes), **30 days** (hourly) or **1 year** (daily). Hover or tap a chart for the value at that time and, for longer periods, the peak. The line above the charts says how fresh the data is, for example **up to date** or **updated 40 min ago**. A gap in a line means the host was offline or the container didn't exist.

The history is built from the figures agents already send, so it adds no work on your servers. While nobody has TainerHub open, agents send a reading every 5 minutes, so a 5-minute point is one reading rather than an average. Containers are followed by name, so a container keeps its history when it's updated or recreated. Storage changes only when it's measured (every half hour). Network points start with the agent version that sends them: for containers, the version after per-container network was added.

The hub keeps 5-minute points for 2 days, hourly points for 30 days and daily points for a year, in its database. For 10 hosts and 100 containers that's about 180,000 rows (roughly 30 MB), written in one batch every 5 minutes.

## Alerts

<img src="images/alerts.png" width="800" alt="The Alerts page: two open alerts, web-unhealthy on server-1 is unhealthy and crashy keeps restarting, and an earlier alert that cleared">

The bell at the top opens **Alerts**: problems TainerHub noticed and notices of what people did, open ones first, then what happened earlier (kept for 90 days). The bell shows how many are open. You see the alerts for the hosts you can see; notices about sign-ins, users, security changes and settings only show to admins with every host. Use **Show** above the earlier ones to hide the lower levels.

TainerHub checks every 30 seconds, from what agents already send, for:

| Alert | When | Default | Level |
| --- | --- | --- | --- |
| **Host offline** | TainerHub hasn't heard from a host's agent | for 5 minutes | critical |
| **Disk almost full** | little free space on the disk with the stacks folder | under 10% free, for 10 minutes | critical |
| **Disk filling up** | at the last 3 days' rate, the disk will be full soon | within 7 days | warning |
| **Host CPU busy** | CPU averaged over 15 minutes | over 90% | warning |
| **Host low on memory** | memory available, averaged over 15 minutes | under 10% | warning |
| **Restart loop** | a container stops 3 times in 10 minutes, or Docker keeps restarting it for 10 minutes | on | error |
| **Unhealthy** | a container's health check keeps failing | for 5 minutes | error |
| **Stopped unexpectedly** | a running container exits with an error code, and nobody stopped it through TainerHub | on | error |
| **Storage growing fast** | a container's storage grows within 24 hours by | 10 GB, or doubles to over 5 GB | warning |
| **Near memory limit** | a container uses most of its memory limit for 15 minutes | over 90% | warning |
| **Update failed** | an [automatic update](#automatic-updates) fails or is rolled back, or updating an agent, Docker Engine or OS packages fails | on | error |
| **Automatic update done** | a notice each time an automatic update replaces a container | off | info |
| **Deploy failed** | deploying, redeploying, stopping, removing or rolling back a stack that someone started fails | on | error |
| **Manual update failed** | updating a container with **Pull & recreate** fails | on | error |
| **Move failed** | moving a stack or container to another host fails, or a hub restart interrupts it | on | error |
| **Move activity** | a move starts or finishes, or an old copy is deleted | on | info |
| **Security change** | a role or a user's hosts change, a passkey, password or recovery codes change, an API token is made or revoked, sign-in or HTTPS settings change, or a host is enrolled again (its old certificate stops working) | on | warning |
| **Failed sign-ins** | this many failed sign-ins within 10 minutes (at most one notice per 10 minutes). The notice names the accounts tried and only counts names that aren't accounts, so a password typed in the username box never reaches a channel | 5 | warning |
| **Stack activity** | someone creates, edits, deploys, stops, removes or rolls back a stack | on | info |
| **Container activity** | someone starts, stops, restarts, updates, creates or removes a container, or removes an image, volume or network; and what each [automatic prune](#automatic-prune) freed, or why it failed | on | info |
| **Host changes** | a host is added, removed or renamed, or its agent, Docker Engine or OS packages are updated | on | info |
| **User changes** | someone is invited, joins or is removed | on | info |
| **Settings changes** | alert rules or channels, registry logins, automatic update or prune settings, or other settings change | on | info |

The activity alerts come from the [audit log](#audit-log), so they say who did what. Automatic updates have their own alerts (**Update failed**, **Automatic update done**), not activity notices.

### Alert levels

Each alert has a level: **info**, **warning**, **error** or **critical**. The table shows the defaults; change one with the menu next to the alert's name under **What to watch**. Each channel gets the alerts at or above its own level (see below), so a phone can get only errors and critical problems while a chat channel gets everything. Where the service has priorities, the level sets them (ntfy: info 2, warning 3, error 4, critical 5; Gotify: 4, 6, 8, 10), Discord colours the message, Apprise uses `info`, `warning` or `failure`, and the JSON webhook sends it as `severity`.

To keep the noise down:

- An alert is **one incident** from when the problem starts until it clears: one message when it starts, one when it clears, nothing in between.
- A problem that clears and **comes back within 30 minutes** reopens the same incident, with a new message (you were told it was over).
- **Host offline** counts from the last time the hub heard from the agent (agents check in every 20 seconds), so the alert comes 5 minutes after a server goes quiet, even one switched off without closing its connection. It clears as soon as the agent reconnects.
- Most alerts clear only once the problem is clearly gone (for example a disk alert set at 10% clears at 12% free), so a value hovering at the line doesn't flap.
- No **Host offline** alerts for 10 minutes after the hub restarts (or is updated), while agents reconnect. A host that never connected isn't reported.
- While a host is offline, its containers' alerts stay as they were: nothing is known about them.
- A container that's removed clears its alerts.

An alert's times are when the problem **began and ended**, not when its wait ran out: an unhealthy container's alert opens after 5 minutes but says it started when Docker first reported it unhealthy. TainerHub uses Docker's own events where it can (a container exiting or failing its health check), the last time it reached a host's agent for **Host offline**, and otherwise the first check that saw the problem. Messages say how long ago it began ("It began 6 minutes ago") rather than a clock time, so they read right in any time zone; the Alerts page shows times in your browser's.

**Update failed**, **Deploy failed**, **Manual update failed** and **Move failed** have no way of clearing on their own until the next try works, so admins can click **Dismiss** (dismissing a failed move's note on its stack or container closes its alert too). Unless dismissed, they close by themselves after 7 days.

Alerts starting and clearing are recorded in the [audit log](#audit-log) (`alert.opened`, `alert.resolved`).

### Where alerts go

Admins with every host choose where alerts are sent, and which alerts to watch for, under **Settings → Alerts**. Click **Add channel**, pick the type, paste the address and click **Send test** to check it arrives:

| Type | Address | Token |
| --- | --- | --- |
| **ntfy** | the topic, for example `https://ntfy.sh/my-servers` | optional: an access token (`tk_…`) or `user:password` |
| **Gotify** | the server, for example `http://192.168.1.10:8080` | the application's token |
| **Discord** | the channel's webhook URL | |
| **Slack** | an incoming webhook URL (Mattermost's work too) | |
| **Apprise** | an [Apprise API](https://github.com/caronc/apprise-api) `/notify/<key>` address, which reaches email, Telegram, Pushover, Matrix and many more | optional |
| **Webhook (JSON)** | any URL; TainerHub posts `event` (`problem`, `recovery`, `info` or `test`), `severity` (the level; none for a test), `title`, `message`, `rule`, `host`, `target`, `incidentId`, `url` and `at` | optional, sent as `Authorization: Bearer` |

Under **Send**, pick which levels the channel gets: **Everything**, **Warning and above** (the default for a new channel), **Error and above** or **Critical only**. Untick **Also send a message when a problem clears** for problems only. The switch on each channel pauses it. Each channel shows when it last sent a message, or why the last try failed. A failed message is tried twice more (after 20 seconds and 2 minutes).

Addresses and tokens often hold a secret (a Discord webhook URL is enough to post to the channel), so they're stored encrypted, like [registry logins](#private-registries), and never shown again: only the address's server is. Adding or changing a channel needs a [recent sign-in](#the-fresh-sign-in-rule). Messages link to TainerHub when HTTPS is set up (they use its public address).

Under **What to watch**, switch alerts on or off and change their numbers and levels, then click **Save rules**. Turning an alert off closes its open incidents without a message.

## Users and roles

<img src="images/users.png" width="900" alt="The Users page: Alex (owner), Jordan (operator, all hosts) and Sam (viewer, limited to nas), a pending invite and three API tokens">

Admins with every host manage users on the **Users** page. Each row shows the user's role and the hosts they can use.

**To invite someone:**

1. Click **Invite someone**.
2. Pick a **Role**. You can't give a role higher than your own.
3. Under **Hosts**, keep **All hosts**, or pick **Only some hosts** and tick them (see [Limiting a user to some hosts](#limiting-a-user-to-some-hosts)).
4. Optionally fill in **Who is it for?**, for example "Alex, for the media server".
5. Click **Create invite link**, then **Copy link**, and send it however you like.

The link works once, for 24 hours. The person picks their own username and password (at least 10 characters) and gets their own recovery codes. Unused invites are listed under **Pending invites**, with **Revoke**.

**To change someone's access**, use **Hosts**, the role menu or the remove button on their row. You can only manage users with a lower role than yours, never your own account, and nobody can change or remove the owner. Removing a user signs them out everywhere and removes their API tokens.

Inviting, changing roles or hosts and removing users need a [recent sign-in](#the-fresh-sign-in-rule).

**API tokens.** Below the users, **API tokens** lists the tokens of users ranked below you, and your own (the owner sees every token), with their access level, expiry and last use. **Revoke** stops one at once. The section only appears when there's a token to show.

### Roles

There are five roles. Each can do everything the one before it can. "Own" means only the stacks the user created and those stacks' containers (see [Power users](#power-users)).

| | Viewer | Power user | Operator | Admin | Owner |
| --- | :-: | :-: | :-: | :-: | :-: |
| See hosts, containers, stacks, images, volumes, networks | ✓ | ✓ | ✓ | ✓ | ✓ |
| Read container logs | ✓ | ✓ | ✓ | ✓ | ✓ |
| Manage their own password, passkeys, recovery codes and sessions | ✓ | ✓ | ✓ | ✓ | ✓ |
| Create and revoke their own API tokens (up to their own role) | ✓ | ✓ | ✓ | ✓ | ✓ |
| New container; create stacks (their deploys are [checked](#what-a-power-users-stack-may-do)) | | ✓ | ✓ | ✓ | ✓ |
| Read and edit stack files; delete stacks | | own | own | ✓ | ✓ |
| Start, stop, restart, pause, kill and remove containers | | own | ✓ | ✓ | ✓ |
| Pull & recreate containers | | own | ✓ | ✓ | ✓ |
| Deploy, pull & redeploy, roll back, start, stop, restart and take down saved stacks | | own | ✓ | ✓ | ✓ |
| Check for image updates; measure host folders | | | ✓ | ✓ | ✓ |
| Pull and remove images; remove networks; prune images, build cache and networks | | | ✓ | ✓ | ✓ |
| See a host's [automatic prune](#automatic-prune) schedule and last result on the Resources page | | | ✓ | ✓ | ✓ |
| See environment values, label values, command arguments and health-check output | | | | ✓ | ✓ |
| Edit any stack without the checks; take over projects; remove a stack from TainerHub only | | | | ✓ | ✓ |
| Move stacks and standalone containers to another host | | | | ✓ | ✓ |
| Turn automatic updates on or off for a stack or container | | | | ✓ | ✓ |
| Dismiss an **Update failed** alert | | | | ✓ | ✓ |
| Delete and prune volumes; remove a container with its volumes | | | | ✓ | ✓ |
| Create [network share volumes](#network-shares-smb-and-nfs) and install the host's mount tools | | | | ✓ | ✓ |
| Open a terminal in a container | | | | ✓ | ✓ |
| Update TainerHub, agents, Docker Engine and OS packages; switch the stats source | | | | ✓ | ✓ |
| View the audit log | | | | ✓ | ✓ |
| Add, rename and remove hosts; create join tokens | | | | ✓ | ✓ |
| Invite users, change roles and hosts, remove users (lower roles only) | | | | ✓ | ✓ |
| See and revoke API tokens of users with a lower role | | | | ✓ | ✓ |
| Settings: HTTPS, passkeys, alerts, automatic update window, [automatic prune](#automatic-prune) (including volumes), registry logins | | | | ✓ | ✓ |
| Manage admins | | | | | ✓ |

The owner is the account created at setup. There is one owner, and nobody else can change or remove it. These rules are enforced by the hub's API, not just hidden in the UI. To script TainerHub, see the [API guide](api.md).

### Power users

A power user runs their own apps without being able to touch anyone else's. They can:

- create containers (**New container**) and stacks (**New stack**);
- start, stop, restart, update, roll back, edit, rename, read the logs of and delete the stacks they created, and those stacks' containers;
- see everything else on their hosts read-only, like a viewer.

TainerHub records who created each stack (every stack created from now on, by anyone). A container belongs to a user when it's part of a stack they created, on that host. So:

- **Older stacks and containers have no owner.** Stacks created before this feature, compose projects started outside TainerHub and plain `docker run` containers are managed by operators and admins only.
- **Removing a user leaves their stacks running, without an owner.** Operators and admins manage them from then on.
- **Power users can't take over** a project started outside TainerHub, and can't remove a stack from TainerHub while leaving it running (**Remove from TainerHub only**): both are admin tasks.
- **Operators rank above power users,** so they can create stacks too, and edit the ones they created. They still run every stack, as before.

On the **Containers** and **Stacks** pages, **Only mine** shows just what you created (on by default for power users), and the host menu shows one host or all of them. The actions you can't take on someone else's things aren't shown. Combine power users with [Limiting a user to some hosts](#limiting-a-user-to-some-hosts) to keep them to, say, one test server.

#### What a power user's stack may do

A compose file can mount the host's disks or run privileged containers, which is root on that host. So when a power user (or an operator) saves a stack, its deploys are checked on the host before anything runs. The deploy fails, with the reasons in its output, if the stack:

- runs privileged, adds capabilities beyond Docker's defaults, or turns off seccomp or AppArmor;
- uses the host's network, PID, IPC, UTS or user namespace, joins another container's network, or maps devices;
- mounts the Docker socket, or any folder outside the stack's own folder (`./config:/config` and `./app.conf:/etc/app.conf:ro` are fine, and so are named volumes);
- mounts the whole stack folder writable, or puts anything the host reads inside a folder a container can write: another bind mount, a stack file, an env file, a secret or a Dockerfile (give each app its own folder, such as `./config` and `./media`). Containers of an earlier version count too, even stopped ones: take the stack down first if one is in the way;
- uses volumes or networks of other stacks (external ones, or ones named after another project), or volume drivers and options that mount host folders;
- reads env files, secrets or labels from outside the stack's folder, or builds from outside it, with host networking or with the agent's SSH keys;
- uses a compose setting TainerHub doesn't know yet.

On **New container** and **New stack** the check runs before you deploy, and anything it would refuse is listed with the other problems. The stack's page says when a stack is checked like this. An admin who saves the stack approves what it does: the check no longer applies, until a power user saves it again. Hosts need an agent from this version or newer to deploy a power user's stack; older agents refuse it.

### Limiting a user to some hosts

<img src="images/user-hosts.png" width="900" alt="The Hosts dialog for a user, limited to two hosts">

By default everyone can use every host, including hosts added later. To limit someone, click **Hosts** on their row, choose **Only some hosts**, tick the hosts and click **Save**. You can also pick hosts when you [invite someone](#users-and-roles). Choose **All hosts** to undo it.

For someone limited to some hosts:

- **They only see their hosts.** Every other host and everything on it is hidden everywhere, including search and the command palette. The API answers `404` for another host's things.
- **Their role applies on their hosts only.** An operator limited to `nas` can restart containers on `nas` and nowhere else.
- **Moving needs both hosts.** They only see the hosts they could move something to.
- **Their API tokens follow** the same hosts, and changes apply at once.
- **Changes apply at once.** Log streams and terminals on a host they lose close within a minute.
- **The audit log** shows them their own actions and entries about their hosts.
- **Alerts and history charts** show only their hosts. Where alerts are sent is hub-wide, so channels get every host's alerts.

**An admin limited to some hosts is a host admin.** On their hosts they can do everything an admin can: edit stacks, open terminals, delete volumes, move things between their hosts, and update the agent, Docker Engine and OS packages. Hub-wide things stay with admins who have every host: **Users**, **Settings**, everyone's API tokens, adding, renaming and removing hosts, and updating TainerHub itself.

A host admin can't include the hub's own server (marked **hub** in the list): root there is root on the hub. Make them an operator there, or give them every host.

An admin with every host can manage a host admin as if their role were lower. The owner always has every host. Changes are recorded in the audit log as `user.hosts_changed`.

## Audit log

<img src="images/audit.png" width="900" alt="The Audit log page">

Admins: **Audit**. Every sign-in and change, newest first, with **When**, **Who**, **Action**, **Target** and **IP**. Use **Filter** to search. The page shows the latest 500 entries and refreshes every 15 seconds. Actions taken with an API token show **via token** and the token's name.

It records, among other things:

- sign-ins (with the method) and failed sign-ins,
- password, passkey and recovery-code changes, and signing out other sessions,
- container actions and terminal sessions,
- stacks created, edited, deployed, rolled back, moved and deleted,
- image, volume and network removals and prunes, and network share volumes,
- hosts added, renamed and removed, and agents enrolled,
- TainerHub, Docker Engine and OS package updates, mount tools installed, and stats-source changes,
- automatic update settings, opt-ins and every update they make,
- automatic prune settings, **Run now**, and what each run freed on each host,
- users invited, joined, changed and removed, and API tokens created and revoked,
- registry logins and HTTPS and sign-in settings,
- alerts starting and clearing, alert rules, and channels added, changed and removed.

Failed sign-ins that hit the rate limit aren't logged, so a flood of attempts can't fill the log.

The hub deletes entries older than 365 days. To change that, set `TAINERHUB_AUDIT_RETENTION_DAYS` on the `tainerhub` service in the hub's compose file (`0` keeps them forever) and run `docker compose up -d`.

## Settings

<img src="images/settings-https.png" width="900" alt="Settings: HTTPS &amp; passkeys, with the steps for Nginx Proxy Manager">

Admins with every host: **Settings**. It has five parts.

- **HTTPS and passkeys.** Whether HTTPS and passkeys are on, and four steps to set them up through your reverse proxy. Once HTTPS is on, a switch makes **accounts with a passkey use it on the secure address**, and a warning appears if no trusted proxy is set. Turning HTTPS on or off and changing the switch need a [recent sign-in](#the-fresh-sign-in-rule). See [HTTPS and passkeys](https-and-passkeys.md).
- **Alerts.** Where alerts are sent and which to watch for. See [Where alerts go](#where-alerts-go).
- **Automatic updates.** The window and the recent results. See [Automatic updates](#automatic-updates).
- **Automatic prune.** The schedule, hosts, what to prune and the last run. See [Automatic prune](#automatic-prune).
- **Container registries.** Logins for private images (below).

### Private registries

<img src="images/registries.png" width="760" alt="Settings: the Container registries card with one saved login">

Click **Add login** under **Container registries** and enter the registry's address (`ghcr.io`, `registry.gitlab.com`, `docker.io`, `myregistry.lan:5000`), a username and a password or access token. For GHCR, use a personal access token with `read:packages`. A Docker Hub login also lifts Docker Hub's anonymous pull limits.

- **Test** has an online host's Docker log in with the saved login, without saving it there.
- A host gets a login only for the command that pulls from that registry (pulls, deploys, Pull & recreate, update checks, TainerHub updates) and keeps nothing.
- Scheduled update checks use the logins, so private images get **update** badges too.
- Passwords are encrypted with a key in the hub's data folder (`/data/registry.key`), and no page or API shows them again. Back up `/data` with the database: without the key, saved passwords must be entered again.
- Changing a login needs a recent sign-in, and API tokens can't do it.

## Account

<img src="images/account.png" width="900" alt="The Account & sign-in page">

Everyone: account menu → **Account & sign-in**. It shows your username and role, and has five cards.

- **Password.** Change it with your current password and a new one (at least 10 characters). If you have passkeys only, **Set password** gives you a second way in. Changing or setting a password signs out your other sessions.
- **Passkeys.** Add one for each device you use (Touch ID, Windows Hello, your phone or a security key): name it and click **Add**. Passkeys need HTTPS, so this works only at TainerHub's secure address; on the LAN address the card links you there. You can't remove your only passkey if you have no password.
- **Recovery codes.** How many unused codes you have left; it turns red at 3 or fewer. **Generate new codes** makes 10 new ones and cancels the old ones.
- **API tokens.** See [API tokens](#api-tokens).
- **Other sessions.** **Sign out other sessions** signs out every other browser and device. This one stays signed in. API tokens keep working.

### API tokens

<img src="images/api-tokens.png" width="900" alt="The Your new API token dialog, with the token, a Copy token button and a curl example">

To create a token under **API tokens**:

1. Name it after what will use it, for example `grafana-dashboard`.
2. Pick its **Access**: **viewer**, **power user**, **operator** or **admin**, up to your own role (the owner can also pick **owner**).
3. Pick when it **Expires**: **30 days**, **90 days** (the default), **1 year** or **Never**.
4. Click **Create**.

The token (`thp_...`) is shown **once**, with **Copy token** and a `curl` command to try it. Keep it in a password manager or your script's secrets.

The list shows each token's name, its first characters, access level, expiry, and when and from where it was last used. **Revoke** stops it at once.

A token never does more than its access level or your current role: if you're made a viewer, your admin token acts as a viewer. Tokens can't do anything that needs a [recent sign-in](#the-fresh-sign-in-rule), such as inviting users, changing roles, adding hosts, changing HTTPS or creating tokens. See the [API guide](api.md) for every endpoint.

### The fresh sign-in rule

Some changes could give someone who stole your session lasting access, so they need a sign-in from **the last 10 minutes**:

- adding or removing a passkey, generating recovery codes, and setting a first password,
- creating an API token,
- inviting users, changing roles or hosts, and removing users,
- adding a host and making a join token,
- turning HTTPS on or off, and the passkey sign-in switch,
- adding, changing or removing registry logins,
- automatic updates: turning a target on or off, changing the window, and **Run now**.

If your sign-in is older, TainerHub asks you to **Sign in again to continue** (a card on the Account page, a dialog elsewhere). Sign in, and you come back to the same page; then try again. API tokens can't make these changes at all.

Changing an existing password doesn't need this, because you type your current password instead.

### Signing in with a recovery code

On the sign-in page, click **Use a recovery code**, enter your username and one code (`XXXX-XXXX-XXXX`), and click **Sign in**. TainerHub takes you to your Account page so you can set a new password or passkey. Each code works once.

## Command palette

<img src="images/command-palette.png" width="900" alt="The command palette">

Press `⌘K` (Mac), `Ctrl+K` (Windows and Linux) or `/`, or click the search box at the top. Type to find pages, containers and hosts. Use the arrow keys and `Enter` to run, and `Esc` to close.

Start with a verb to act on a container straight away:

| Type | Does |
| --- | --- |
| `restart pihole` | Restarts the container named pihole. |
| `logs npm` | Opens npm's logs. |
| `stop server-1/mosquitto` | Stops mosquitto on server-1, when several hosts have one. |
| `details grafana` | Opens grafana's details panel. |

The verbs are `start`, `stop`, `restart`, `pause`, `unpause`, `kill`, `remove`, `logs` and `details`. Matching uses the host name, container name and image. Actions that change things ask for confirmation like the buttons do and need the operator role (power users get them for their own containers); viewers can use `logs` and `details`.

## Phone layout

<p>
<img src="images/mobile-overview.png" width="260" alt="The Overview page on a phone">
&nbsp;&nbsp;
<img src="images/mobile-containers.png" width="260" alt="The Containers page on a phone, with each container as a card">
</p>

TainerHub works in a phone's browser. The menu becomes a tab bar along the bottom of the screen (swipe it sideways if your role shows more pages than fit). Two-column pages such as the Overview stack into one column, and the Containers list shows each container as a card with its buttons underneath. Everything else works as on a computer, including logs and the command palette (tap the search box).

### Install it as an app

TainerHub can go on your home screen and open in its own window, without the browser's address bar:

- **iPhone and iPad:** open TainerHub in Safari, tap **Share**, then **Add to Home Screen**.
- **Android, and Chrome or Edge on a computer:** use **Install app** (or **Add to Home screen**) in the browser's menu.

The app opens at the Overview with the TainerHub icon, and keeps you signed in as the browser does. It's the same web UI the hub serves, so it updates with the hub and needs nothing installed on your servers. It needs the hub to be reachable: it doesn't work offline and doesn't keep copies of your data on the device.

#### Picking up a new version

Pages that are already open, such as the app on your phone or a browser tab left open, notice when the hub has been updated and load the new version:

- **When you come back to it** (open the app again, switch back to the tab), it reloads straight away, on the same page.
- **While you're looking at it**, or **when reloading could lose something** (unsaved stack edits, the New container or New stack form, a field you're typing in), it doesn't reload by itself. A banner says **TainerHub was updated** with a **Reload** button.

It checks when the page comes back and every 5 minutes while it's open, by asking the hub for its start page (a couple of kilobytes). If a reload still gets the old version (a cache in the way), it shows the banner rather than reloading again.

### Tablets and foldables

On a touch screen at least 768 pixels wide (an iPad or other tablet, or a foldable such as iPhone Duo opened up), the screen splits in two. The page stays on the left and a container's details open on the right instead of covering the page, so you can go down the list and see each one beside it. The list switches to cards when its side is too narrow for the full table.

- **iPad held upright:** the page uses the whole screen until you pick a container, then the screen splits down the middle.
- **iPad on its side:** the page gets about 60% and the details about 40%. On the Containers page the right side waits for you to pick a container.
- **Narrow windows (Slide Over, half of Split View, a small Stage Manager window):** the phone layout, with the tab bar at the bottom. Wider windows get the split. The layout follows the window as you resize it.
- **iPad with a trackpad or keyboard:** still treated as a touch screen, and ⌘K opens the command palette.

On a foldable the split follows the fold, and the layout follows the hinge as you move it. Fold the phone shut and the outer screen gets the phone layout (bottom tab bar, details as a full-screen panel). Open it and the two halves come back. Half-open works like open, on the inner screen. A computer with a mouse keeps the slide-over details panel whatever its window size.

To reach TainerHub from outside your home network, use a VPN or [HTTPS through your reverse proxy](https-and-passkeys.md). Don't expose port 8585.

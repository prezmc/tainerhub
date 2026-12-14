# Getting started

This guide takes you from nothing to a TainerHub that manages all your Docker servers.

TainerHub has two parts:

- **The hub**: the web UI, the API and a small Postgres database. You run one.
- **The agent**: a small container on each Docker server you want to manage. It connects *out* to the hub, so managed servers open no ports.

The hub's compose file includes an agent for the hub's own server, so that server is managed from the start.

## Requirements

- A Linux server with Docker Engine and the Docker Compose plugin (`docker compose version` must work).
- Shell access as root, or as a user in the `docker` group.
- `curl` or `wget`, for the one-line installer.
- Other servers you want to manage need Docker and the Compose plugin too, and must reach the hub on port 7443.
- A 64-bit OS on `amd64` or `arm64`. TainerHub's images are built for those two.
- Outbound internet access, to pull images from `ghcr.io` and Docker Hub. The hub also asks GitHub for the newest TainerHub and Docker Engine versions.

## 1. Install the hub

### One-line installer

On the server that will run the hub:

```bash
curl -fsSL https://raw.githubusercontent.com/prezmc/tainerhub/main/install.sh | sh
```

The script:

1. Checks that Docker and the Compose plugin work.
2. Downloads the hub's `compose.yml` into `~/tainerhub`. It never overwrites a `compose.yml` that is already there.
3. Pulls the images and runs `docker compose up -d`.
4. Waits up to 2 minutes for the hub to report healthy.
5. Prints the database password and your one-time setup link.

It's safe to run again. If setup isn't finished, it prints a fresh link.

Two optional environment variables change its defaults:

| Variable | What it does |
| --- | --- |
| `TAINERHUB_DIR` | Install somewhere other than `~/tainerhub`. |
| `TAINERHUB_HOST` | The address to print in the setup link, if the script guesses the wrong IP. |

### By hand

The installer does no more than this:

```bash
mkdir -p ~/tainerhub && cd ~/tainerhub
curl -fsSLO https://raw.githubusercontent.com/prezmc/tainerhub/main/deploy/hub/compose.yml
docker compose up -d
docker exec tainerhub /tainerhub db-password   # save this
docker exec tainerhub /tainerhub setup-link    # open http://<server IP>:8585 + what this prints
```

The compose file starts three containers:

| Container | What it is |
| --- | --- |
| `tainerhub` | The hub: web UI and API on port 8585, agent gateway on port 7443. |
| `tainerhub-agent` | The agent for this server. It enrolls itself with the hub. |
| `tainerhub-postgres` | The database. It sits on an internal Docker network that only the hub can reach. |

## 2. Save the database password

Postgres starts with a well-known default password. On first start the hub replaces it with a random one and saves it in its `/data` volume. You won't need it day to day, but save a copy in your password manager in case you ever restore the database without that volume. To print it again:

```bash
docker exec tainerhub /tainerhub db-password
```

To choose the password yourself, put `DB_PASSWORD=...` in a `.env` file next to the hub's `compose.yml` **before the first start**. The hub then leaves it alone, and `db-password` has nothing to show.

## 3. Create your account

Open the setup link the installer printed, for example:

```
http://192.168.1.10:8585/setup?token=...
```

The link works for 15 minutes. Lost it, or too late? Print a fresh one:

```bash
docker exec tainerhub /tainerhub setup-link
```

It prints only the path (`/setup?token=...`). Add it to `http://<server IP>:8585`, or open `http://<server IP>:8585` and paste it into the **Setup link or token** box.

On **Create your account**:

1. Enter a **Username** (for example `admin`) and, if you like, a **Display name**.
2. Enter a **Password** of at least 10 characters, twice.
3. Click **Create account**.

This first account is the **owner**. TainerHub then shows 10 recovery codes. Save them somewhere safe, outside TainerHub: each one signs you in once if you lose your password. Click **I've saved them, continue**.

From now on you sign in with your username and password over plain HTTP. That's fine on a home network. To add HTTPS and passkeys later, see [HTTPS and passkeys](https-and-passkeys.md).

<img src="images/login.png" width="900" alt="The TainerHub sign-in page">

> **Plain HTTP is for your LAN only.** Until you set up HTTPS, passwords and session cookies cross the network unencrypted. Don't expose port 8585 to the internet.

## 4. Add your other servers

The hub's own server shows up under **Hosts** a few seconds after the hub starts. To add each other server (you need to be an admin with access to every host):

1. Go to **Hosts** and click **Add host**.
2. Enter a **Name**, for example `server-2` or `nas`. It's only how the server appears in TainerHub.
3. Check **Hub address for agents**. This is where the new agent connects: the hub's port 7443, directly, never through a reverse proxy. The best choice is already selected. The list offers, best first: `TAINERHUB_AGENT_ADDR` if you set it on the hub, addresses your other agents already use ("used by nas"), the address you chose last time, and the address you opened TainerHub on. Your reverse proxy's name and IP are never listed. If the list is empty or nothing fits, choose **Another address…** and type the hub server's LAN IP with `:7443`, for example `192.168.1.10:7443`.
4. Click **Create join token**. If your sign-in is more than 10 minutes old, TainerHub asks you to **Sign in again** first and then brings you back.
5. Copy the one-line command and run it on the new server, as root or as a user in the `docker` group:

   ```bash
   curl -fsSL "http://192.168.1.10:8585/join/<one-time token>?hub=192.168.1.10:7443" | sh
   ```

The host turns green in TainerHub once its agent connects.

<img src="images/add-host-dialog.png" width="380" alt="The Add a host dialog: a Name field and Hub address for agents set to server-1.lan:7443, used by nas">

The command:

1. Checks that Docker and the Compose plugin work.
2. Stops if a container called `tainerhub-agent` already exists on that server.
3. Writes the agent's `compose.yml` into `~/tainerhub-agent`. An existing one is renamed to `compose.yml.bak.<timestamp>`.
4. Starts the agent and waits up to 90 seconds for it to connect.

The command works **once** and expires **one hour** after you created it. If it expires, open the host's `…` menu on its card and pick **New join token**. It asks for the hub address again.

The new server must reach two addresses: the hub's port 7443, where the agent connects, and the address the command downloads the installer from.

**If you opened TainerHub through a reverse proxy** (an `https://` name), the dialog also shows **Download the installer from**:

- **the hub directly** (the default) downloads from `http://<hub address for agents>:8585`. The new server can reach it whenever it can reach port 7443. The one-time token crosses your network over plain HTTP.
- **this page's address** downloads through your proxy over HTTPS. A proxy Access List may refuse a server on another subnet or VLAN, and curl then stops with `curl: (22) ... 403`. See [Troubleshooting](troubleshooting.md#the-install-command-fails-with-curl-22--403).

### Setting up the agent by hand

Prefer not to pipe a script into `sh`? In the same dialog, open **Set it up by hand instead**. It shows the agent's compose file with the join token filled in:

1. Save it as `~/tainerhub-agent/compose.yml` on the new server.
2. Run `docker compose up -d` in that folder.

The file looks like this:

```yaml
services:
  tainerhub-agent:
    image: ghcr.io/prezmc/tainerhub-agent:latest
    container_name: tainerhub-agent
    restart: unless-stopped
    read_only: true
    security_opt: ["no-new-privileges:true"]
    cap_drop: [ALL]
    healthcheck:
      test: ["CMD", "/tainerhub-agent", "healthcheck"]
      interval: 30s
      timeout: 5s
      retries: 3
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock
      - tainerhub-agent:/data
      # Compose stacks. Keep the same path on both sides (relative bind mounts).
      - /opt/tainerhub/stacks:/opt/tainerhub/stacks
      # Read-only: lets the agent read container CPU and memory from the kernel,
      # which costs the server far less than asking Docker. Optional.
      - /sys/fs/cgroup:/host/sys/fs/cgroup:ro
      # Read-only: the host's /proc, for its network byte counters on the Hosts
      # page (the agent's own container has its own network). Optional.
      - /proc:/host/proc:ro
      # Read-only: the firmware's tables, for the memory type and speed on the
      # Hosts page (Docker hides /sys/firmware from containers). Optional.
      - /sys/firmware:/host/sys/firmware:ro
    environment:
      TAINERHUB_HUB: 192.168.1.10:7443
      # One-time token, valid for 1 hour. It can be removed after the first start.
      TAINERHUB_JOIN_TOKEN: thj1_...
volumes:
  tainerhub-agent:
```

What each volume is for:

| Volume | Purpose |
| --- | --- |
| `/var/run/docker.sock` | How the agent talks to Docker on that server. |
| `tainerhub-agent:/data` | The agent's certificate. Keep this volume, or the agent has to enroll again. |
| `/opt/tainerhub/stacks` | Where [stacks](features.md#stacks) are written. It must be the same path on both sides. |
| `/sys/fs/cgroup` (read-only) | Lets the agent read CPU and memory from the kernel instead of asking Docker. Optional, but lighter on the server. |
| `/proc` (read-only) | The host's network byte counters (in `/proc/1/net/dev`), for the network figures on the Hosts page. The agent's container has its own network, so without this it can't see the host's traffic. Optional. |

## 5. Open the right ports

| Port | On | Who needs to reach it |
| --- | --- | --- |
| 8585 | the hub | Your browser (or your reverse proxy, once you add HTTPS). Also each new server, once, to download the agent installer. |
| 7443 | the hub | Every agent. Always directly, **never through a reverse proxy**. |

Managed servers open no ports. Their agents connect out to the hub.

Port 7443 uses mutual TLS. A reverse proxy would end the TLS connection and strip the agents' client certificates, so agents must reach the hub directly, by LAN IP, a LAN name or a VPN address. Agents trust the hub by its private certificate authority, not by hostname, so any address that reaches it works.

Docker-published ports bypass `ufw`. To limit who can reach 8585 or 7443, use the `DOCKER-USER` iptables chain. For example, once everyone uses HTTPS through a proxy at `192.168.1.20`, this blocks port 8585 from everything else:

```bash
sudo iptables -I DOCKER-USER -p tcp -m conntrack --ctorigdstport 8585 ! -s 192.168.1.20 -j DROP
```

Rules added like this don't survive a reboot unless you save them with your distribution's tooling.

## 6. Keep TainerHub up to date

Each green build of TainerHub's `main` branch publishes new images. The hub asks GitHub for the newest one. Admins see the result in the update card at the top of **Hosts**:

- **Update** on a server's row updates that server's TainerHub containers.
- **Update everything** updates the other servers first and the hub's own server last.
- A server is listed even when TainerHub is the latest version if one of its TainerHub containers has a newer image, such as the hub's database (`postgres:17-alpine`). **Update** then recreates just those, keeping their volumes and settings; TainerHub pauses for a few seconds while its database restarts.

Only TainerHub's own containers are recreated. Your other containers aren't touched. When the hub's server is updated, the hub restarts, and the page reconnects and reloads by itself, usually within a minute or two. Other open pages, such as the app on your phone, load the new version when you next open them (see [Picking up a new version](features.md#picking-up-a-new-version)).

How it works: the agent on each server starts a short-lived helper container. The helper runs `docker compose up -d --pull always` for the compose project the agent belongs to, then removes itself. On the hub's server that project is `~/tainerhub`, so the hub and its database are updated too.

An update also adds the read-only network mount (the host's `/proc`) to an agent that lacks it, so the Hosts page can show that server's network figures. The card says **also adds a read-only network mount** on those rows. First the agent checks that this server's Docker can mount it, by starting a throwaway container with it. Then the helper writes the mount into TainerHub's `compose.override.yml` (see [section 7](#7-add-the-read-only-mounts-older-installs)), checks the merged compose files, and runs the update with it. If any of that doesn't work, the update still goes ahead, without the mount, and the host card keeps saying **needs the /proc mount**. That happens when:

- this server's Docker can't mount it,
- a `compose.override.yml` TainerHub didn't write is already there (it's left untouched),
- compose rejects the files or fails with the mount, or
- the agent doesn't stay running for 10 seconds with it.

TainerHub's file is then put back as it was. Agents from before this version get the mount on their next update after this one.

To update by hand, run this in `~/tainerhub` on the hub's server and in `~/tainerhub-agent` on each other server:

```bash
docker compose pull && docker compose up -d
```

You need this if the hub was installed without its built-in agent: it can't update itself, and the card says so.

The same card also lists **Docker Engine** and **Operating system** package updates for each server, and installs them when you ask. See [Hosts](features.md#hosts).

## 7. Add the read-only mounts (older installs)

New installs give the agent two optional read-only mounts. Installs from before them can add each one with a click, after you update the agent:

| Mount | What it's for | Where to click |
|---|---|---|
| `/sys/fs/cgroup` | Lighter stats: container CPU and memory from the kernel's cgroup files, which costs the server much less than asking Docker. | **Turn on lighter stats**, in the **Container stats** section of the Hosts update card. |
| `/proc` | Network figures: the host's network byte counters, in `/proc/1/net/dev`. The agent's container has its own network, so without this it can't see the host's traffic. | **Add it**, on the host card's **Network** row, where it says **needs the /proc mount**. |

Either button (or, for the network mount, an [update](#6-keep-tainerhub-up-to-date)):

- first checks that this server's Docker can mount the path, by starting a throwaway container with it. If it can't, nothing is changed and the button says why,
- writes a `compose.override.yml` next to the agent's compose file, adding the mount. When TainerHub already wrote that file for the other mount, it keeps that one too, and
- recreates only the agent. If the agent doesn't stay running with the mount, TainerHub's file is put back as it was and the agent is recreated without it.

Your other containers, and the hub, aren't touched. The network figures appear with the agent's second reading after it restarts.

If a `compose.override.yml` that TainerHub didn't write is already there, or you edited TainerHub's, TainerHub leaves it alone. Add the line under the agent's `volumes:` yourself, then run `docker compose up -d`:

```yaml
      - /sys/fs/cgroup:/host/sys/fs/cgroup:ro
      - /proc:/host/proc:ro
```

Lighter stats need cgroup v2. Without the mount, or on cgroup v1, the agent asks Docker instead. If the numbers ever look wrong, **Use Docker instead** on the same card switches a server back.

## 8. Uninstall

**A managed server.**

1. In TainerHub, open **Hosts**, the host's `…` menu, and click **Remove host**. Its certificate stops working at once, and the stacks TainerHub saved for that host are deleted from TainerHub.
2. On the server, run:

   ```bash
   cd ~/tainerhub-agent && docker compose down -v
   ```

`-v` deletes the agent's certificate volume. Your other containers keep running. Stack folders in `/opt/tainerhub/stacks` stay on the server; delete them yourself if you no longer need them.

**The hub.** On the hub's server:

```bash
cd ~/tainerhub && docker compose down       # stop it, keep the data
cd ~/tainerhub && docker compose down -v    # stop it and delete all its data
```

`down -v` deletes the database, the hub's certificate authority and the database password. There is no undo. Every agent would have to enroll again with a new hub.

## Next steps

- [Features](features.md): every page in detail, including the phone layout.
- [HTTPS and passkeys](https-and-passkeys.md): put TainerHub behind Nginx Proxy Manager.
- [API](api.md): create a token under **Account & sign-in → API tokens** and script anything the UI does.
- [Security](security.md): how TainerHub protects your servers, and a hardening checklist.
- [Troubleshooting](troubleshooting.md): common problems and fixes.

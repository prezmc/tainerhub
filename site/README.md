# tainerhub.dev

The project website. It's a static page with no build tools:

| File | What it is |
| --- | --- |
| `index.html`, `style.css`, `main.js` | The page, its styles and the mobile menu, copy buttons and screenshot carousel. |
| `build.sh` | Copies the page, `docs/logo.svg` and every `docs/images/…` file the page uses into one folder. Fails if an image or a linked guide is missing. |
| `CNAME` | The custom domain. |

Screenshots aren't copied into `site/`. The page refers to `images/<name>` and `build.sh` takes them from `docs/images`, so updating a screenshot there updates the site too.

## Preview locally

```bash
make site
python3 -m http.server 8765 --directory _site
```

Then open <http://localhost:8765>.

## How it's deployed

`.github/workflows/pages.yml` runs `site/build.sh` and deploys `_site` to GitHub Pages on every push to `main` that changes `site/`, `docs/images/`, `docs/logo.svg` or the workflow itself. Pull requests only build it. It never builds images, and `ci.yml` ignores pushes that only touch `site/` or `pages.yml`. To redeploy by hand, run the **pages** workflow from the Actions tab.

## One-time setup: GitHub Pages and Cloudflare DNS

Do these in order. `.dev` domains only work over HTTPS (the whole `.dev` top-level domain is on the browsers' HSTS preload list), so the site won't open at `tainerhub.dev` until GitHub has issued its certificate in step 5.

### 1. Turn on GitHub Pages for the repository

1. Open the repository on GitHub → **Settings** → **Pages**.
2. Under **Build and deployment → Source**, choose **GitHub Actions**.
3. Go to **Actions → pages → Run workflow** (branch `main`), or push a change under `site/`.
4. When it's green, the site is live at **<https://prezmc.github.io/tainerhub/>**. Check it there before you touch DNS.

   That address is a preview: once the custom domain is set (step 4), GitHub redirects it to `https://tainerhub.dev`.

### 2. Verify the domain in your GitHub account

Verifying stops anyone else from using `tainerhub.dev` or its subdomains for their Pages site.

1. GitHub → your profile picture → **Settings** → **Pages** (under *Code, planning, and automation*).
2. **Add a domain** → enter `tainerhub.dev` → **Add domain**.
3. GitHub shows a TXT record. Keep the page open.
4. In Cloudflare → `tainerhub.dev` → **DNS → Records → Add record**:

   | Type | Name | Content | TTL |
   | --- | --- | --- | --- |
   | TXT | the name GitHub shows, `_github-pages-challenge-prezmc` | the value GitHub shows | Auto |

   Cloudflare adds `.tainerhub.dev` to the name for you.
5. Back on GitHub, click **Verify**. If it says it can't find the record yet, wait a few minutes and try again. Leave the TXT record in place afterwards.

### 3. Add the DNS records in Cloudflare

In Cloudflare → `tainerhub.dev` → **DNS → Records**, first delete any existing `A`, `AAAA` or `CNAME` records for `tainerhub.dev` (shown as `@`) and `www`, for example a parking page. Then add these, all with **Proxy status: DNS only** (grey cloud) and TTL **Auto**:

| Type | Name | Content |
| --- | --- | --- |
| A | `@` | `185.199.108.153` |
| A | `@` | `185.199.109.153` |
| A | `@` | `185.199.110.153` |
| A | `@` | `185.199.111.153` |
| AAAA | `@` | `2606:50c0:8000::153` |
| AAAA | `@` | `2606:50c0:8001::153` |
| AAAA | `@` | `2606:50c0:8002::153` |
| AAAA | `@` | `2606:50c0:8003::153` |
| CNAME | `www` | `prezmc.github.io` |

The `www` record points at `prezmc.github.io`, without `/tainerhub`. GitHub sends `www.tainerhub.dev` on to `tainerhub.dev` by itself.

If the domain has any **CAA** records, add one that allows `letsencrypt.org`, or GitHub can't get a certificate. With no CAA records at all, there's nothing to do.

#### Proxied or DNS only?

Keep all of them **DNS only** (grey cloud) at least until step 5 is done. With the orange cloud on, GitHub sees Cloudflare's addresses instead of its own, so its DNS check fails and it can't issue the certificate.

DNS only is the simplest setup and the one to keep: GitHub serves the site over HTTPS with its own certificate and its own CDN, so Cloudflare's proxy adds little for a static site.

If you do want the proxy later (orange cloud), turn it on only after **Enforce HTTPS** is ticked, and first set **SSL/TLS → Overview → encryption mode** to **Full (strict)** (or at least **Full**). **Never use Flexible**: Cloudflare would then talk to GitHub over plain HTTP, GitHub would redirect it to HTTPS, and the browser would loop until it gives up with "too many redirects". Note that GitHub may also fail to renew its certificate while the proxy is on; if Pages later complains about the certificate, switch the records back to DNS only.

### 4. Set the custom domain on the repository

1. Repository → **Settings** → **Pages** → **Custom domain**: enter `tainerhub.dev` → **Save**.
2. GitHub runs a DNS check. It should end with a green **DNS check successful**. If it doesn't, wait a few minutes (DNS can take a while to spread) and click **Check again**.

With a deploy from GitHub Actions, this setting is what counts. The `site/CNAME` file is kept for reference, so the domain is written down in the repository too.

### 5. Turn on Enforce HTTPS

1. Still on **Settings → Pages**, wait until **Enforce HTTPS** can be ticked. GitHub requests a Let's Encrypt certificate after the DNS check passes. That usually takes a few minutes, sometimes up to an hour; until then the box is greyed out with "Not yet available for your site because the certificate has not finished being issued".
2. Tick **Enforce HTTPS**.

If it's still not available after an hour: check that every record is DNS only and that there's no CAA record blocking Let's Encrypt, then remove the custom domain, **Save**, add it again and **Save**. That makes GitHub try again.

### 6. Check that it works

From a terminal:

```bash
dig +short tainerhub.dev A
```

Expect the four `185.199.10x.153` addresses (not Cloudflare addresses such as `104.x` or `172.67.x`).

```bash
dig +short tainerhub.dev AAAA
```

Expect the four `2606:50c0:800x::153` addresses.

```bash
dig +short www.tainerhub.dev CNAME
```

Expect `prezmc.github.io.`.

```bash
curl -sI https://tainerhub.dev | head -n 5
```

Expect `HTTP/2 200` and `server: GitHub.com`.

```bash
curl -sI https://www.tainerhub.dev | grep -i -E '^(HTTP|location)'
```

Expect a `301` with `location: https://tainerhub.dev/`.

```bash
curl -sI https://prezmc.github.io/tainerhub/ | grep -i -E '^(HTTP|location)'
```

Expect a `301` with `location: https://tainerhub.dev/`.

Then open <https://tainerhub.dev> in a browser, check the padlock and that the screenshots and tour video load, and try it on a phone.

### Troubleshooting

| What you see | What to do |
| --- | --- |
| "DNS check unsuccessful" or "improperly configured" | Check the records against the table in step 3, that every one is DNS only, and that no old `A`/`AAAA`/`CNAME` records are left. Wait a few minutes and **Check again**. |
| "Too many redirects" | A Cloudflare record is proxied with SSL mode **Flexible**. Set the records to DNS only, or set the mode to **Full (strict)**. |
| Browser refuses to connect, or a certificate error | The certificate isn't issued yet (step 5). `.dev` never falls back to HTTP, so the site won't open until it is. |
| 404 "There isn't a GitHub Pages site here" | Pages source isn't **GitHub Actions**, the **pages** workflow hasn't deployed yet, or the custom domain isn't saved on the repository. |
| Old page after a change | Check the **pages** run under Actions finished, then reload without the cache. GitHub's CDN can hold a page for up to 10 minutes. |

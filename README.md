# samba-admin-ui

[![GitHub Repo](https://img.shields.io/badge/GitHub-Repository-blue?logo=github)](https://github.com/florianibach/samba-admin-ui)

[![DockerHub Repo](https://img.shields.io/badge/Docker_Hub-Repository-blue?logo=docker)](https://hub.docker.com/r/floibach/samba-admin-ui)


A simple web UI to manage Samba users and shares for homelab environments.

This project is intentionally minimal and opinionated: it focuses on the most common Samba tasks without trying to replace full system configuration or enterprise tooling.

---
This project is built and maintained in my free time.  
If it helps you or saves you some time, you can support my work on [![BuyMeACoffee](https://raw.githubusercontent.com/pachadotdev/buymeacoffee-badges/main/bmc-black.svg)](https://buymeacoffee.com/floibach)

Thank you for your support!


## Features

### Samba
- List Samba users
- Create Samba users (with password confirmation)
- Enable / disable Samba users
- Delete Samba users
- Create, enable, disable and delete Samba shares
- UI-managed shares are kept separate from manually managed shares

### Linux (read-only in UI)
- List Linux users (UID ≥ 1000)
- Show UID and group IDs
- Indicate whether a Samba user exists as a Linux user

### Architecture
- Runs fully containerized
- Uses SQLite for internal state
- Linux users are created automatically on container start if missing
- On first start, the container creates a default `smb.conf` if none exists
- No direct editing of system files through the UI
- Runs on Raspberry Pi

---

## Non-Goals

This project deliberately does **not** aim to:
- Replace full Samba configuration management
- Edit advanced Samba options
- Manage Linux groups or ACLs via UI (planned post-MVP)
- Be an enterprise-ready or multi-tenant solution

This is a **homelab-focused tool**.

---

## Docker Usage

The example below uses the published Docker Hub image. The repository's
[`docker-compose.yml`](docker-compose.yml) builds from source and uses
machine-specific bind paths; adapt those paths if you use it instead. Both
setups mount `/etc/samba` as a directory, without a separate `smb.conf` mount.

### Minimal `docker-compose.yml`

Replace `/srv/disk0` with an existing directory on the Docker host that you want to share.

```yaml
services:
  samba-admin-ui:
    image: floibach/samba-admin-ui:latest
    container_name: samba-admin-ui
    ports:
      - "${UI_BIND_IP:-127.0.0.1}:8080:8080"
      # Uncomment to allow SMB clients to connect over the network:
      # - "445:445/tcp"
    volumes:
      # Writable Samba configuration and UI-managed share definitions
      - ./samba-admin-ui/samba:/etc/samba

      # Samba internal databases (users, passwords, state)
      - ./samba-admin-ui/samba-lib:/var/lib/samba

      # Internal app database (SQLite)
      - ./samba-admin-ui/data:/data

      # Actual share paths on the host
      - /srv/disk0:/shares
```

Run `docker compose up -d`, then open `http://localhost:8080` on the Docker host.
The container creates `./samba-admin-ui/samba/smb.conf` if the file is absent.

### Optional admin login

Existing deployments can keep running without an application login. **Without authentication, anyone who can reach the UI can change your Samba setup.** The examples bind the UI port to localhost; if you need a different bind address, set `UI_BIND_IP` and restrict access. An authenticated HTTPS reverse proxy (preserving the original `Host`) or an SSH tunnel is recommended for remote access.

To enable Basic Auth, save the [Compose override](compose.auth.yml) as `compose.auth.yml` next to your Compose file, and create its password file once:

```sh
(umask 077; mkdir -p secrets && set -C && openssl rand -base64 32 > secrets/ui_admin_password)
docker compose -f docker-compose.yml -f compose.auth.yml up -d
```

Sign in as `admin` with the password in the file. Set `UI_ADMIN_USER` to change the username. `UI_ADMIN_PASSWORD_FILE` enables the login and points to the file inside the container. When set, the app refuses to start if the file is unreadable or is not a single line of at least 20 bytes. Keep it private and restart the container after rotating the password. Do not expose Basic Auth over plain HTTP to the network. The admin login is separate from Samba users.

### Using an existing `smb.conf`

Before starting the container, copy your config to `./samba-admin-ui/samba/smb.conf`.
It must be a regular file. Add this line at the end of its `[global]` section, before any share sections:

```ini
include = /etc/samba/shares.d/ui/shares.conf
```

Keep the `/etc/samba` directory mount writable so the UI can manage share definitions under `shares.d`. Do not add a separate `smb.conf` bind mount to this example.
If your custom configuration disables NetBIOS, set `ENABLE_NMBD=false` for the container. `SMB_CONF` selects the same file for the UI, Samba tools and daemons.

### Troubleshooting: `smb.conf` is a directory

If you used an older example with a separate `smb.conf` bind mount, Docker Compose may have created a directory at a missing host file path. Remove the separate file-mount line from Compose and check `./samba-admin-ui/samba/smb.conf` on the Docker host. If that path is a directory, inspect it and move it aside without deleting its contents. Then rerun `docker compose up -d` to generate the default file, or place your own config there first.

---

## Important Notes

* The container runs as **root** to manage Samba and Linux users.
* Linux users are created without passwords and with `nologin`.
* Only users with UID ≥ 1000 are shown in the Linux users overview.
* This tool assumes you know what you are doing — it is designed for trusted environments.

---

## Data Persistence

You should persist at least:

* `/var/lib/samba` – Samba users and passwords
* `/data/` – internal application state
* `/etc/samba` – `smb.conf` and UI-managed shares under `shares.d`


---

## Project Status

**MVP – stable and usable**

Planned post-MVP features:

* Linux user management
* Improved responsive UI

---

## License

MIT

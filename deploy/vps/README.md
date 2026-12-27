# Single VPS beta setup (Debian 13)

This is an experiment on one VPS. It is not an anonymity service. Keep relay
exit traffic disabled and do not use it for sensitive activity.

## Install files

Run these commands from the repository on your build machine. Replace the IP
with the VPS address if you are deploying elsewhere:

```sh
VPS=root@YOUR_VPS_ADDRESS
scp dist/bnw-linux-amd64 "$VPS:/tmp/bnw"
scp deploy/vps/https_server.py "$VPS:/tmp/https_server.py"
scp -r demo-site "$VPS:/tmp/demo-site"
scp deploy/systemd/*.service "$VPS:/tmp/"
scp deploy/vps/bnwrc "$VPS:/tmp/bnwrc"
```

On the VPS, as root:

```sh
apt update
apt install -y openssl
useradd --system --home-dir /var/lib/bnw --create-home --shell /usr/sbin/nologin bnw
install -d -o bnw -g bnw -m 0700 /var/lib/bnw/data
install -d -o root -g root -m 0755 /opt/bnw /etc/bnw /srv/bnw-site
install -o root -g root -m 0755 /tmp/bnw /opt/bnw/bin/bnw
install -o root -g root -m 0644 /tmp/https_server.py /opt/bnw/https_server.py
cp -a /tmp/demo-site/. /srv/bnw-site/
chown -R root:root /srv/bnw-site
install -o root -g bnw -m 0640 /tmp/bnwrc /etc/bnw/bnwrc
```

The HTTPS listener needs a certificate and key before its service starts. This
wildcard certificate is for beta testing only and is not publicly trusted:

```sh
openssl req -x509 -newkey rsa:2048 -nodes -days 365 \
  -keyout /var/lib/bnw/data/site-tls.key \
  -out /var/lib/bnw/data/site-tls.crt \
  -subj '/CN=*.bnw' -addext 'subjectAltName=DNS:*.bnw'
chown bnw:bnw /var/lib/bnw/data/site-tls.key /var/lib/bnw/data/site-tls.crt
chmod 0600 /var/lib/bnw/data/site-tls.key
chmod 0644 /var/lib/bnw/data/site-tls.crt
```

Change the advertised IP in `bnw-relay1.service`, `bnw-relay2.service`, and
`bnw-relay3.service` before installing them. Open inbound TCP `7000:7003` in
both the VPS firewall and provider firewall. Do not expose site ports `1565`
or `8443`; they are loopback-only.

```sh
install -o root -g root -m 0644 /tmp/bnw-directory.service /etc/systemd/system/
install -o root -g root -m 0644 /tmp/bnw-relay1.service /etc/systemd/system/
install -o root -g root -m 0644 /tmp/bnw-relay2.service /etc/systemd/system/
install -o root -g root -m 0644 /tmp/bnw-relay3.service /etc/systemd/system/
install -o root -g root -m 0644 /tmp/bnw-website.service /etc/systemd/system/
install -o root -g root -m 0644 /tmp/bnw-https-website.service /etc/systemd/system/
install -o root -g root -m 0644 /tmp/bnw-hidden-service.service /etc/systemd/system/
systemctl daemon-reload
systemctl enable --now bnw-directory
```

The directory creates `/var/lib/bnw/data/dir.key.pub`. Start the relays and
site listeners, then start the hidden service:

```sh
systemctl enable --now bnw-relay1 bnw-relay2 bnw-relay3
systemctl enable --now bnw-website bnw-https-website
systemctl enable --now bnw-hidden-service
journalctl -u bnw-hidden-service -n 30 --no-pager
```

The hidden-service log prints its `.bnw` address. Keep
`/var/lib/bnw/data/site.key` and `dir.key` private and back them up offline.
The service address depends on `site.key`; restoring a different key creates a
different address.

## Update the client

Copy `/var/lib/bnw/data/dir.key.pub` from the VPS to `data/dir-vps.key.pub` on
the client, then use `bnwrc-vps`:

```sh
install -d -m 0700 data
chmod 0600 data/dir-vps.key.pub
./bin/bnw proxy -config bnwrc-vps
```

Set the browser's SOCKS5 proxy to `127.0.0.1:5165` and enable proxy DNS. Open
the `.bnw` address printed in the VPS journal. HTTPS uses the beta self-signed
certificate, so the browser will show a certificate warning.

## Operations

```sh
systemctl status 'bnw-*'
journalctl -u bnw-directory -u bnw-relay1 -u bnw-relay2 -u bnw-relay3 --since today
systemctl restart bnw-relay1 bnw-relay2 bnw-relay3 bnw-hidden-service
```

Directory relay registrations and service descriptors are currently in memory;
they are repopulated as the services start. The directory key and service key
are persistent and must be backed up. A single VPS is a single point of failure
and a single operator controls all relays.

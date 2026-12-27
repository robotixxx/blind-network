# Add a non-exit relay

This guide adds one relay to the current BNW directory. Use a VPS or Linux
machine with a stable public address. Keep general internet exit traffic
disabled with `-disable-exit`.

## Requirements

- A Linux 64-bit machine with outbound TCP access to the BNW directory and
  current relays.
- An inbound TCP port, for example `7005`, allowed in both the host firewall
  and VPS provider firewall.
- The `bnw-linux-amd64` executable from the
  [v0.0.1 release](https://github.com/robotixxx/blind-network/releases/tag/v0.0.1).
- The public directory key at `deploy/vps/dir-vps.key.pub` in this repository.

## Start a relay

Copy the binary and public key to the machine, then run:

```sh
mkdir -p ~/bnw/data
cd ~/bnw
chmod 0755 ./bnw-linux-amd64
./bnw-linux-amd64 relay \
  -nick relay-yourname \
  -listen 0.0.0.0:7005 \
  -advertise YOUR_PUBLIC_IP:7005 \
  -dir http://162.35.12.214:7000 \
  -dir-pub ./dir-vps.key.pub \
  -identity ./data/relay-yourname.key \
  -disable-exit
```

Replace `YOUR_PUBLIC_IP` with the relay machine's public IP. Keep the terminal
running. The relay registers itself with the directory and should appear in
later signed relay lists. The identity key file is created automatically; keep
it private and reuse it after restarts so the relay keeps its identity.

For a firewall using UFW, an administrator can allow the selected port with:

```sh
sudo ufw allow 7005/tcp
```

Also open the same port in the VPS provider's firewall. Do not remove
`-disable-exit`; an exit relay can carry other people's general internet
traffic and needs an explicit policy and operational review.

## Run it as a service

For a persistent relay, create a systemd unit based on
`deploy/systemd/bnw-relay1.service`. Give it its own nickname, port, advertised
IP, and identity path. Run it as an unprivileged account and keep the identity
file readable only by that account.

Adding a relay does not make BNW production-ready. The shared directory remains
centralized, and the protocol has not had an independent security audit.

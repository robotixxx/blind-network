# Host or edit a BNW website

There are two common tasks: edit the shared demo page, or host your own `.bnw`
site. The shared network is for experiments. Do not put private information on
the demo site.

## Edit the shared first website

The first site is:

`http://aglisfx5b3kn6ajuk5foc3gyf6lvjmy3ypoetqqzk3zkif4fp6caf6xb.bnw/`

Its source file in this repository is `demo-site/index.html`. Edit that file,
commit and push your changes, then update `/srv/bnw-site/index.html` on a VPS
where you have administrator access. Restart its website service after copying
the file:

```sh
sudo systemctl restart bnw-website
```

If you are using the project VPS, use your own authorized SSH account and key;
never share a private SSH key. The VPS deploy guide explains the service setup.

## Make a small HTML site

Create a folder and an `index.html` file:

```sh
mkdir -p site
cat > site/index.html <<'EOF'
<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><title>My BNW site</title></head>
<body><h1>Hello from my BNW site</h1><p>This page is served through BNW.</p></body>
</html>
EOF
```

Start a local web server in one terminal:

```sh
python3 -m http.server 1565 --bind 127.0.0.1 --directory site
```

On Windows, Python can use the same command in PowerShell if Python is
installed. Keep this process running.

## Make a PHP site

Install PHP on the machine that will host the site. Put an `index.php` file in
the `site` folder, then run:

```sh
php -S 127.0.0.1:1565 -t site
```

On Windows PowerShell, use `php -S 127.0.0.1:1565 -t .\site`. This built-in PHP
server is for testing; use a maintained web server for a serious site. Keep it
bound to `127.0.0.1` so it is not directly exposed to the internet.

## Publish it as a `.bnw` site

Use the BNW client package from the [v0.0.1 release](https://github.com/robotixxx/blind-network/releases/tag/v0.0.1).
The included `bnwrc-vps` file points to the shared directory, and the public
key file verifies the directory's signed relay list. Make sure both are beside
the client and that the key is at `data/dir-vps.key.pub`.

In a second terminal, from the folder with the BNW executable and config, run:

```sh
./bnw serve -config bnwrc-vps -identity data/my-site.key -target 127.0.0.1:1565
```

On Windows, use:

```powershell
.\bnw.exe serve -config .\bnwrc-vps -identity .\data\my-site.key -target 127.0.0.1:1565
```

The command prints your site's `.bnw` address. Keep both the website server and
the `bnw serve` process running. In Firefox, use the BNW SOCKS5 proxy and open
`http://YOUR-ADDRESS.bnw/`.

Keep `data/my-site.key` private and backed up. It determines the `.bnw`
address; if you lose it, the service gets a new address. To change the page,
edit `site/index.html` or `site/index.php`; the local server will serve the new
contents on the next request. Restart `bnw serve` if you stop it. The address
stays the same while you keep the same key.

## Add HTTPS to your own site

HTTPS needs a TLS server and a service-port mapping to its local listener. See
the configuration examples in the main README. The shared demo currently uses
a self-signed test certificate, which browsers do not trust automatically.

#!/usr/bin/env python3
"""Small TLS wrapper for Python's standard-library static file server."""

from http.server import SimpleHTTPRequestHandler, ThreadingHTTPServer
import ssl


class Server(ThreadingHTTPServer):
    daemon_threads = True


httpd = Server(("127.0.0.1", 8443), SimpleHTTPRequestHandler)
httpd.timeout = 30
context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
context.load_cert_chain("/var/lib/bnw/data/site-tls.crt", "/var/lib/bnw/data/site-tls.key")
httpd.socket = context.wrap_socket(httpd.socket, server_side=True)
httpd.serve_forever()

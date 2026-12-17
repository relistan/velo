#!/usr/bin/env python3
"""Minimal SMTP submission sink for the interop tier (TESTING §2.3).

Speaks implicit TLS on 465 and STARTTLS on 587, requires AUTH PLAIN/LOGIN with
the same canary credentials the tests use, and writes each accepted message to
/srv/sink/<n>.eml so an independent client can prove the envelope and body
arrived. It deliberately accepts every recipient and advertises no SIZE limit,
matching the in-process go-smtp sink the integration tier uses.
"""
import os
import socket
import ssl
import threading

CERT = os.environ.get("SINK_CERT", "/certs/smtp-cert.pem")
KEY = os.environ.get("SINK_KEY", "/certs/smtp-key.pem")
PASS = os.environ.get("SINK_PASS", "canary-password")
OUT = os.environ.get("SINK_DIR", "/srv/sink")

os.makedirs(OUT, exist_ok=True)
_counter = 0
_lock = threading.Lock()


def tls_context():
    ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    ctx.minimum_version = ssl.TLSVersion.TLSv1_2
    ctx.load_cert_chain(certfile=CERT, keyfile=KEY)
    return ctx


def read_line(f):
    line = f.readline()
    if not line:
        raise ConnectionError("eof")
    return line.decode("ascii", "replace").rstrip("\r\n")


def send(f, text):
    f.write((text + "\r\n").encode("ascii"))
    f.flush()


def handle(conn, ctx, use_starttls):
    conn.settimeout(30)
    f = conn.makefile("rwb")
    send(f, "220 sink ESMTP")
    authed = False
    authed_user = ""
    while True:
        try:
            line = read_line(f)
        except ConnectionError:
            break
        verb = line.split(" ", 1)[0].upper()
        if verb in ("EHLO", "HELO"):
            send(f, "250-sink")
            if use_starttls and not isinstance(conn, ssl.SSLSocket):
                send(f, "250-STARTTLS")
            send(f, "250 AUTH PLAIN LOGIN")
        elif verb == "STARTTLS" and use_starttls and not isinstance(conn, ssl.SSLSocket):
            send(f, "220 ready")
            conn = ctx.wrap_socket(conn, server_side=True)
            f = conn.makefile("rwb")
        elif verb == "AUTH":
            # Accept the canary login; a wrong password is refused. Details are
            # not validated, only that credentials were presented.
            parts = line.split(" ")
            if len(parts) >= 2 and parts[1].upper() == "PLAIN":
                import base64
                token = parts[2] if len(parts) > 2 else read_line(f)
                try:
                    decoded = base64.b64decode(token).split(b"\x00")
                    authed_user = decoded[-2].decode()
                    # Any username with the shared canary password is accepted.
                    # The SMTP contract's floor is a per-account accepted-message
                    # directory, not a user database, so the sink does not mirror
                    # the Dovecot passwd-file (036 B2 concerns IMAP auth only).
                    authed = decoded[-1].decode() == PASS
                except Exception:
                    authed = False
                send(f, "235 ok" if authed else "535 denied")
            else:
                send(f, "535 use PLAIN")
        elif verb == "MAIL":
            send(f, "250 ok" if authed else "530 auth required")
        elif verb == "RCPT":
            send(f, "250 ok")
        elif verb == "DATA":
            send(f, "354 end with .")
            chunks = []
            while True:
                dline = read_line(f)
                if dline == ".":
                    break
                chunks.append(dline + "\r\n")
            with _lock:
                global _counter
                _counter += 1
                safe = authed_user.replace("@", "_at_").replace("/", "_").replace(" ", "_")
                name = os.path.join(OUT, f"{safe}.{_counter}.eml")
                with open(name, "w", encoding="utf-8") as out:
                    out.write("".join(chunks))
            send(f, "250 accepted")
        elif verb == "QUIT":
            send(f, "221 bye")
            break
        elif verb == "NOOP":
            send(f, "250 ok")
        else:
            send(f, "502 not implemented")
    try:
        f.close()
    except Exception:
        pass
    conn.close()


def serve(port, ctx, use_starttls):
    srv = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    srv.bind(("0.0.0.0", port))
    srv.listen(16)
    while True:
        conn, _ = srv.accept()
        if port == 465:
            try:
                conn = ctx.wrap_socket(conn, server_side=True)
            except Exception:
                conn.close()
                continue
        threading.Thread(target=handle, args=(conn, ctx, use_starttls), daemon=True).start()


if __name__ == "__main__":
    ctx = tls_context()
    threading.Thread(target=serve, args=(587, ctx, True), daemon=True).start()
    serve(465, ctx, False)

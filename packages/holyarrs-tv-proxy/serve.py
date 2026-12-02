"""Run proxy.py on a chosen address, answering only to the named Host headers."""
import logging
import os
import sys

import proxy


def main(argv=None, *, environ=os.environ, serve=proxy.ThreadingHTTPServer.serve_forever):
    parser = proxy.Parser(description=__doc__, allow_abbrev=False)
    parser.add_argument("--upstream", required=True, type=proxy.upstream_url, help="HolyArrs base URL")
    parser.add_argument("--listen", required=True, help="address to bind")
    parser.add_argument("--port", required=True, type=int, choices=range(65536), metavar="PORT")
    parser.add_argument("--allow-host", action="append", default=[], metavar="HOST:PORT",
                        help="extra Host header to accept; loopback is always accepted")
    args = parser.parse_args(argv)
    logging.basicConfig(level=logging.INFO, format="%(levelname)s %(message)s")
    with proxy.make_server((args.listen, args.port), args.upstream, environ=environ) as server:
        server.allowed_hosts.update(args.allow_host)
        proxy.LOG.info("listening on %s:%d", *server.server_address[:2])
        serve(server)
    return 0


if __name__ == "__main__":
    sys.exit(main())

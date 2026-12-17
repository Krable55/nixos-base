"""Write the live-shape title fixtures: the upstream bodies of the protected Python tests (tests/holyarrs-tv-proxy/title_support.py).

Run:  python3 -I -B gen_fixtures.py   (from this directory; never writes bytecode; reads the protected tests, writes only here)
"""
import json
import os
import sys

sys.dont_write_bytecode = True
HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.abspath(os.path.join(HERE, "..", "..", "..", "..", "..", ".."))
sys.path.insert(0, os.path.join(ROOT, "tests", "holyarrs-tv-proxy"))  # python -I leaves the script directory out
import title_support as ts  # noqa: E402

routes = ts.routes()
files = {"movie": ts.movie(), "show": ts.show(), "library_movie": routes["/api/v1/titles/71"], "library_show": routes["/api/v1/titles/72"],
         "episodes": routes[ts.FILES], "season": routes[ts.SEASON_META], "extras": routes["/api/v1/extras/movie/501"],
         "more_from": routes[ts.META + "movie/501/more-from"], "reviews": routes[ts.META + "movie/501/reviews"],
         "people": routes[ts.PEOPLE % 1]}
for name, value in files.items():
    with open(os.path.join(HERE, name + ".json"), "w") as handle:
        json.dump(value, handle, indent=1, sort_keys=True, ensure_ascii=True)
        handle.write("\n")
print("wrote", ", ".join(sorted(files)))

#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""amp-table.py: the Smart Display 8's speaker amplifier table from Lenovo's OEM app, for unit-files.sh.

usage: amp-table.py <app.apk> <registers.bin>

<app.apk> is the unit's OEM app, com.google.android.things.sparrow.oem (the Smart Clock's package name:
the two share Lenovo's Android Things app), /oem/app/com.google.android.things.sparrow.oem/app.apk on
the Android the unit came with. The Smart Display 8's TAS5825M is set up with the static short[][]
AmpSetupValues.registers, read with ../sparrow/oem-tables.py's walk of the class's static
initializer. Writes one (register, value) byte pair per write, in the app's order, and prints the
count (1535 on the unit seen so far). Stops on a missing table or a row that is not a byte pair.
"""
import importlib.util
import io
import os
import sys
import zipfile

CLASS = "Lcom/google/android/things/sparrow/oemcustom/audio/AmpSetupValues;"
TABLE = "registers"


def table(apk_bytes):
    """The app (as bytes) -> the table as (register, value) byte pairs. ValueError if it has none."""
    here = os.path.dirname(os.path.abspath(__file__))
    spec = importlib.util.spec_from_file_location("oem_tables", os.path.join(here, "..", "sparrow", "oem-tables.py"))
    ot = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(ot)
    ot.CLASS = CLASS
    with zipfile.ZipFile(io.BytesIO(apk_bytes)) as z:
        found = ot.tables(ot.Dex(z.read("classes.dex")))
    if TABLE not in found:
        raise ValueError(f"AmpSetupValues.{TABLE} is not in the app (found: {', '.join(sorted(found)) or 'none'})")
    data = bytearray()
    for i, pair in enumerate(found[TABLE]):
        if len(pair) != 2 or not all(0 <= v <= 0xFF for v in pair):
            raise ValueError(f"{TABLE}[{i}] is not a (register, value) byte pair: {pair}")
        data += bytes(pair)
    return bytes(data)


def main(apk, out):
    try:
        with open(apk, "rb") as f:
            data = table(f.read())
    except ValueError as e:
        sys.exit(f"amp-table.py: {e}")
    with open(out, "wb") as f:
        f.write(data)
    print(f"{out}: {len(data) // 2} writes")


if __name__ == "__main__":
    if len(sys.argv) != 3:
        sys.exit(__doc__)
    main(sys.argv[1], sys.argv[2])

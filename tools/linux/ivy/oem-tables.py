#!/usr/bin/env python3
"""oem-tables.py: the setup tables of the speaker amplifier and the microphone converter from the retail
firmware of a Smart Display 7, as factory-tables.py takes them from the factory firmware.

usage: oem-tables.py <app.apk> <outdir>

The app is the unit's own OEM app, /app/com.google.android.things.sparrow.oem/app.apk on its oem_a: the same
package as the Smart Clock's, with this display's tables in a class of its own, so ../sparrow/oem-tables.py
reads them. Writes amp_hiz.bin, amp_init.bin and mic_init.bin, and prints the counts (28, 1667 and 46 in the
retail firmware seen so far). The microphone table is not the factory firmware's: it has the converter send
32-bit samples, which echod reads from the table (mic/ivy.go). The tables are Lenovo's: never commit or
publish them.
"""
import importlib.util
import os
import sys

sys.dont_write_bytecode = True
SPARROW = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "sparrow", "oem-tables.py")


def reader():
    """The Smart Clock's reader, looking in this display's class."""
    spec = importlib.util.spec_from_file_location("sparrow_oem_tables", SPARROW)
    m = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(m)
    m.CLASS = "Lcom/google/android/things/sparrow/oemcustom/Ivy;"
    return m


if __name__ == "__main__":
    if len(sys.argv) != 3:
        sys.exit(__doc__)
    reader().main(sys.argv[1], sys.argv[2])

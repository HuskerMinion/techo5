#!/usr/bin/env python3
"""Offline tests for techo5-lib.sh's t5_wifi_country: the country the joined network announces is
read from the scan results until it is there, not once. No root, no Docker, no network: iw is a stub.

    python3 tools/test_wifi_country.py
"""
import os
import subprocess
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
LIB = os.path.join(HERE, 'linux', 'techo5-lib.sh')

# iw, as t5_wifi_country uses it. `scan dump` prints the joined network without a country until it
# has been asked $IW_BARE times (the count is kept in $IW_STATE/dumps), then with $IW_COUNTRY when
# that is set; `reg set` records the country, which `reg get` then reports as in force.
IW = r'''#!/bin/sh
case "$*" in
"dev wlan0 scan dump")
	n=$(cat "$IW_STATE/dumps" 2>/dev/null || echo 0)
	echo $((n+1)) > "$IW_STATE/dumps"
	echo "BSS aa:bb:cc:dd:ee:01(on wlan0)"
	echo "	Country: US	Environment: Indoor/Outdoor"
	echo "BSS aa:bb:cc:dd:ee:02(on wlan0) -- associated"
	echo "	freq: 2462.0"
	if [ "$n" -ge "${IW_BARE:-0}" ] && [ -n "${IW_COUNTRY:-}" ]; then
		echo "	Country: $IW_COUNTRY	Environment: Indoor/Outdoor"
	fi;;
"reg reload") ;;
"reg set "*) echo "$3" > "$IW_STATE/country";;
"reg get") echo "global"; echo "country $(cat "$IW_STATE/country" 2>/dev/null || echo 00): DFS-UNSET";;
*) echo "iw stub: $*" >&2; exit 1;;
esac
'''


class WifiCountry(unittest.TestCase):
    def country(self, **env):
        """Runs t5_wifi_country; returns what it logged, how often the scan results were read, how
        many seconds it slept and the country in force afterwards."""
        with tempfile.TemporaryDirectory() as d:
            os.mkdir(os.path.join(d, 'bin'))
            iw = os.path.join(d, 'bin', 'iw')
            with open(iw, 'w') as f:
                f.write(IW)
            os.chmod(iw, 0o755)
            env = dict(os.environ, PATH=os.path.join(d, 'bin') + ':' + os.environ.get('PATH', ''),
                       LIB=LIB, IW_STATE=d, **{k: str(v) for k, v in env.items()})
            r = subprocess.run(['sh', '-c', r'''
                log() { echo "log: $*"; }
                sleep() { echo "$1" >> "$IW_STATE/slept"; }
                . "$LIB"
                t5_wifi_country
            '''], env=env, capture_output=True, text=True)
            self.assertEqual(r.returncode, 0, r.stdout + r.stderr)

            def read(name, default=''):
                try:
                    with open(os.path.join(d, name)) as f:
                        return f.read()
                except FileNotFoundError:
                    return default
            return (r.stdout + r.stderr, int(read('dumps', '0')), len(read('slept').split()),
                    read('country').strip())

    def test_a_country_already_in_the_results_is_taken_at_once(self):
        out, dumps, slept, country = self.country(IW_COUNTRY='DE')
        self.assertIn('log: wifi: country DE asked, from the network; in force: DE\n', out)
        self.assertEqual((dumps, slept, country), (1, 0, 'DE'))

    def test_a_country_that_arrives_a_moment_after_the_join_is_waited_for(self):
        # The joined network's entry has no country for the first two reads; another network's
        # country (US, above it in the results) is never taken for it.
        out, dumps, slept, country = self.country(IW_COUNTRY='DE', IW_BARE=2)
        self.assertIn('log: wifi: country DE asked, from the network; in force: DE\n', out)
        self.assertNotIn('world domain', out)
        self.assertEqual((dumps, slept, country), (3, 2, 'DE'))

    def test_a_network_that_announces_none_is_asked_five_times_and_no_more(self):
        out, dumps, slept, country = self.country()
        self.assertEqual((dumps, slept), (5, 4))
        if country:  # this machine's zone.tab knew the time zone file's zone: not what is tested
            return
        self.assertIn('log: wifi: no country from the network or the time zone; the radio stays on the world domain\n', out)

    def test_the_number_of_reads_can_be_set(self):
        _, dumps, slept, _ = self.country(T5_COUNTRY_TRIES=2)
        self.assertEqual((dumps, slept), (2, 1))
        out, dumps, slept, country = self.country(IW_COUNTRY='PT', IW_BARE=1, T5_COUNTRY_TRIES=2)
        self.assertIn('in force: PT', out)
        self.assertEqual((dumps, slept, country), (2, 1, 'PT'))

    def test_a_placeholder_country_is_not_one(self):
        # XX is what an access point with no country set announces: waited out like none at all.
        _, dumps, slept, country = self.country(IW_COUNTRY='XX', T5_COUNTRY_TRIES=3)
        self.assertEqual((dumps, slept), (3, 2))
        self.assertNotEqual(country, 'XX')


if __name__ == '__main__':
    unittest.main()

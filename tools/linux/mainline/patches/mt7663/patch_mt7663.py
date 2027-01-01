#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-2.0
"""Shared mainline 6.18 patches for MediaTek MT7663 SDIO Wi-Fi (mt7663s) and Bluetooth (btmtksdio).

Used by Echo Show 8 2nd gen (`athena`), Echo Dot 4th gen (`brownie`), and Echo Dot 5th gen
(`cannoli`). All four patches are idempotent on an already-patched kernel tree and preserve the
exact C text originally proven on `athena` so `athena`'s kernel binary and GPL source tarball stay
byte-for-byte identical.

Usage:
    patch_mt7663.py all KTREE
    patch_mt7663.py <bdaddr|p192|late-register|firmware-hold> KTREE
"""
import sys


def patch_btmtksdio_bdaddr(tree, quiet_prefix=False):
    """Restore a mgmt-configured public BD_ADDR at the end of every btmtksdio setup."""
    mark = "athena: keep public address"
    rel = "drivers/bluetooth/btmtksdio.c"
    p = tree + "/" + rel
    label = rel if quiet_prefix else p
    with open(p, encoding="utf-8") as f:
        s = f.read()
    if mark in s:
        print(label + ": already patched")
        return
    old = """\tdefault:
\t\treturn -ENODEV;
\t}

\trettime = ktime_get();
"""
    new = """\tdefault:
\t\treturn -ENODEV;
\t}

\t/* athena: keep public address. One set through mgmt is programmed
\t * again on every setup: the controller may lose it while the
\t * Bluetooth function is off.
\t */
\tif (bacmp(&hdev->public_addr, BDADDR_ANY)) {
\t\terr = btmtk_set_bdaddr(hdev, &hdev->public_addr);
\t\tif (err < 0)
\t\t\tbt_dev_warn(hdev, "Failed to restore public address (%d)",
\t\t\t\t    err);
\t}

\trettime = ktime_get();
"""
    assert s.count(old) == 1, (rel, s.count(old))
    s = s.replace(old, new)
    with open(p, "w", encoding="utf-8") as f:
        f.write(s)
    print(label + ": patched")


def patch_btmtksdio_p192(tree):
    """Report MT7663 P-256 link keys as P-192 since the controller encrypts classic links with E0."""
    mark = "athena: P-192 link keys"
    p = tree + "/drivers/bluetooth/btmtksdio.c"
    with open(p, encoding="utf-8") as f:
        s = f.read()
    if mark in s:
        print(p + ": already patched")
        return
    a = """\t/* When someone waits for the WMT event, the skb is being cloned
\t * and being processed the events from there then.
\t */
\tif (test_bit(BTMTKSDIO_TX_WAIT_VND_EVT, &bdev->tx_state)) {"""
    assert s.count(a) == 1, a
    s = s.replace(a, """\t/* athena: P-192 link keys. The MT7663 makes P-256 keys but encrypts
\t * with E0, so the core would drop the link ("Missing AES-CCM usage").
\t * Report the key as its P-192 kind (8 -> 5, 7 -> 4).
\t */
\tif (evt == HCI_EV_LINK_KEY_NOTIFY && bdev->data->chipid == 0x7663 &&
\t    skb->len == HCI_EVENT_HDR_SIZE + sizeof(struct hci_ev_link_key_notify)) {
\t\tstruct hci_ev_link_key_notify *ev = (void *)(skb->data + HCI_EVENT_HDR_SIZE);

\t\tif (ev->key_type == HCI_LK_AUTH_COMBINATION_P256)
\t\t\tev->key_type = HCI_LK_AUTH_COMBINATION_P192;
\t\telse if (ev->key_type == HCI_LK_UNAUTH_COMBINATION_P256)
\t\t\tev->key_type = HCI_LK_UNAUTH_COMBINATION_P192;
\t}

""" + a)
    with open(p, "w", encoding="utf-8") as f:
        f.write(s)
    print(p + ": patched")


def patch_btmtksdio_late_register(tree):
    """Register btmtksdio 8 seconds after boot so mt7663s starts the shared MT7663 chip first."""
    mark = "athena: register late"
    p = tree + "/drivers/bluetooth/btmtksdio.c"
    with open(p, encoding="utf-8") as f:
        s = f.read()
    if mark in s:
        print(p + ": already patched")
        return
    assert "athena: wait for Wi-Fi" not in s, "check the file out first: the open-sleep patch is in it"
    a = "module_sdio_driver(btmtksdio_driver);\n"
    assert s.count(a) == 1, a
    s = s.replace(a, """/* athena: register late. Wi-Fi (mt7663s) starts the shared MT7663 in the first seconds of boot;
 * Bluetooth enabling its function at the same time left the chip answering neither driver on some
 * boots. The driver registers this long after boot, so it binds and sets hci0 up after Wi-Fi.
 */
#define BTMTKSDIO_REGISTER_DELAY_S\t8

static void btmtksdio_register_work(struct work_struct *work)
{
\tint err = sdio_register_driver(&btmtksdio_driver);

\tif (err)
\t\tpr_err("btmtksdio: registering the driver failed: %d\\n", err);
}

static DECLARE_DELAYED_WORK(btmtksdio_reg_work, btmtksdio_register_work);

static int __init btmtksdio_init(void)
{
\tpr_info("btmtksdio: registering in %ds, after Wi-Fi has started the chip\\n",
\t\tBTMTKSDIO_REGISTER_DELAY_S);
\tschedule_delayed_work(&btmtksdio_reg_work, BTMTKSDIO_REGISTER_DELAY_S * HZ);
\treturn 0;
}
module_init(btmtksdio_init);

static void __exit btmtksdio_exit(void)
{
\tcancel_delayed_work_sync(&btmtksdio_reg_work);
\tsdio_unregister_driver(&btmtksdio_driver);
}
module_exit(btmtksdio_exit);
""")
    if "#include <linux/workqueue.h>" not in s:
        s = s.replace("#include <linux/gpio/consumer.h>\n",
                      "#include <linux/gpio/consumer.h>\n#include <linux/workqueue.h>\n", 1)
    with open(p, "w", encoding="utf-8") as f:
        f.write(s)
    print(p + ": patched")


def patch_mt7663s_firmware_hold(tree):
    """Load and retain the four MT7663 firmware files at init while the initramfs is still mounted."""
    mark = "athena: hold firmware"
    p = tree + "/drivers/net/wireless/mediatek/mt76/mt7615/sdio.c"
    with open(p, encoding="utf-8") as f:
        s = f.read()
    if mark in s:
        print(p + ": already patched")
        return
    pairs = [
        ("#include <linux/kernel.h>\n",
         "#include <linux/firmware.h>\n#include <linux/kernel.h>\n"),
        ("module_sdio_driver(mt7663s_driver);\n",
         """/* athena: hold firmware. The firmware comes from the initramfs, which the
 * real root replaces after the initcalls. Load it here, while it is still
 * there, and keep it: later requests by name (the init work below, btmtksdio)
 * share the held copy instead of looking on the real root.
 */
static const char * const mt7663s_held_fw_names[] = {
\tMT7663_OFFLOAD_ROM_PATCH,
\tMT7663_OFFLOAD_FIRMWARE_N9,
\tMT7663_ROM_PATCH,
\tMT7663_FIRMWARE_N9,
};

static const struct firmware *mt7663s_held_fw[ARRAY_SIZE(mt7663s_held_fw_names)];

static int __init mt7663s_init(void)
{
\tint i, held = 0;

\tfor (i = 0; i < ARRAY_SIZE(mt7663s_held_fw_names); i++) {
\t\tif (!firmware_request_nowarn(&mt7663s_held_fw[i],
\t\t\t\t\t     mt7663s_held_fw_names[i], NULL))
\t\t\theld++;
\t\telse
\t\t\tmt7663s_held_fw[i] = NULL;
\t}
\tpr_info("mt7663s: holding %d of %zu firmware files\\n", held,
\t\tARRAY_SIZE(mt7663s_held_fw_names));

\treturn sdio_register_driver(&mt7663s_driver);
}
module_init(mt7663s_init);

static void __exit mt7663s_exit(void)
{
\tint i;

\tsdio_unregister_driver(&mt7663s_driver);
\tfor (i = 0; i < ARRAY_SIZE(mt7663s_held_fw); i++)
\t\trelease_firmware(mt7663s_held_fw[i]);
}
module_exit(mt7663s_exit);
"""),
    ]
    for a, b in pairs:
        assert s.count(a) == 1, (a, s.count(a))
        s = s.replace(a, b)
    with open(p, "w", encoding="utf-8") as f:
        f.write(s)
    print(p + ": patched")


def apply_all(tree):
    """Apply all four shared MT7663 6.18 patches idempotently to tree."""
    patch_btmtksdio_bdaddr(tree, quiet_prefix=True)
    patch_btmtksdio_p192(tree)
    patch_btmtksdio_late_register(tree)
    patch_mt7663s_firmware_hold(tree)


def main(argv):
    if len(argv) != 3:
        print("usage: patch_mt7663.py <all|bdaddr|p192|late-register|firmware-hold> KTREE", file=sys.stderr)
        return 2
    cmd, tree = argv[1], argv[2]
    if cmd == "bdaddr":
        patch_btmtksdio_bdaddr(tree, quiet_prefix=True)
    elif cmd == "p192":
        patch_btmtksdio_p192(tree)
    elif cmd == "late-register":
        patch_btmtksdio_late_register(tree)
    elif cmd == "firmware-hold":
        patch_mt7663s_firmware_hold(tree)
    elif cmd == "all":
        apply_all(tree)
    else:
        print("unknown patch step: %s" % cmd, file=sys.stderr)
        return 2
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))

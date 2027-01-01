// SPDX-License-Identifier: GPL-2.0-only
/*
 * TECHO5 speaker trial of the Echo Show 5 1st gen (checkers) and Show 8 1st gen (crown) only: what the speaker amplifier's enable line
 * (GPIO35, low is ON) and the RT5616's registers really are, read from the pin controller and from the
 * codec over I2C, past the sound driver's own variables and its register cache. It only reads.
 *
 *   cat /sys/module/techo5_spk_probe/parameters/state
 *
 * Built against the trial kernel by build.sh SPEAKER_TRIAL=1 and carried by the speaker trial image alone.
 */
#include <linux/i2c.h>
#include <linux/mfd/syscon.h>
#include <linux/module.h>
#include <linux/moduleparam.h>
#include <linux/of.h>
#include <linux/regmap.h>

/* Offsets in mediatek,pctl-regmap, as in pinctrl-mt8163.c: 16 pins a register, 5 pin modes a register. */
#define PIN		35
#define PORT		((PIN >> 4) << 4)
#define PINBIT		BIT(PIN & 0xf)
#define REG_DIR		(0x000 + PORT)
#define REG_DOUT	(0x400 + PORT)
#define REG_DIN		(0x500 + PORT)
#define REG_MODE	(0x600 + ((PIN / 5) << 4))

static int probe_pin(char *buf, int len)
{
	struct device_node *np = of_find_compatible_node(NULL, NULL, "mediatek,mt8163-pinctrl");
	struct regmap *map;
	u32 mode, dir, dout, din;

	if (!np)
		return scnprintf(buf + len, PAGE_SIZE - len, "gpio35=missing");
	map = syscon_regmap_lookup_by_phandle(np, "mediatek,pctl-regmap");
	of_node_put(np);
	if (IS_ERR(map) || regmap_read(map, REG_MODE, &mode) || regmap_read(map, REG_DIR, &dir) ||
	    regmap_read(map, REG_DOUT, &dout) || regmap_read(map, REG_DIN, &din))
		return scnprintf(buf + len, PAGE_SIZE - len, "gpio35=unreadable");
	return scnprintf(buf + len, PAGE_SIZE - len, "mode=%u dir=%s out=%u in=%u",
			 (mode >> (3 * (PIN % 5))) & 7, dir & PINBIT ? "out" : "in",
			 !!(dout & PINBIT), !!(din & PINBIT));
}

static int state_get(char *buf, const struct kernel_param *kp)
{
	/* volumes and mutes, differential line-out, mixers, power, clock, GPIO, ID (rt5616.h) */
	static const u8 regs[] = { 0x02, 0x03, 0x05, 0x19, 0x29, 0x2a, 0x45, 0x4f, 0x52, 0x53,
				   0x61, 0x63, 0x65, 0x66, 0x73, 0x80, 0xc0, 0xc1, 0xff };
	struct device_node *np = of_find_compatible_node(NULL, NULL, "realtek,rt5616");
	struct i2c_client *client = np ? of_find_i2c_device_by_node(np) : NULL;
	int len = probe_pin(buf, 0);
	unsigned int i;

	of_node_put(np);
	if (!client)
		return len + scnprintf(buf + len, PAGE_SIZE - len, " codec=missing\n");
	for (i = 0; i < ARRAY_SIZE(regs); i++) {
		int v = i2c_smbus_read_word_swapped(client, regs[i]);

		if (v < 0)
			len += scnprintf(buf + len, PAGE_SIZE - len, " r%02x=error", regs[i]);
		else
			len += scnprintf(buf + len, PAGE_SIZE - len, " r%02x=0x%04x", regs[i], v);
	}
	put_device(&client->dev);
	return len + scnprintf(buf + len, PAGE_SIZE - len, "\n");
}

static const struct kernel_param_ops state_ops = { .get = state_get };
module_param_cb(state, &state_ops, NULL, 0400);
MODULE_PARM_DESC(state, "GPIO35 and the RT5616's registers, read now");

static int __init probe_init(void)
{
	return 0;
}
module_init(probe_init);

static void __exit probe_exit(void)
{
}
module_exit(probe_exit);

MODULE_DESCRIPTION("TECHO5 speaker trial: read GPIO35 and the RT5616's registers");
MODULE_AUTHOR("TECHO5");
MODULE_LICENSE("GPL");

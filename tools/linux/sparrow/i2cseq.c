/* i2cseq BUS ADDR FILE: write each 2-byte (register, value) pair in FILE to the I2C device, in order,
   as Lenovo's OEM app does (Lenovo.writeI2cCommands). Used for the TAS5805M amp and the TLV320 mic ADC. */
#include <fcntl.h>
#include <stdio.h>
#include <stdlib.h>
#include <unistd.h>
#include <sys/ioctl.h>
#include <linux/i2c-dev.h>
int main(int c, char **v) {
  if (c != 4) { fprintf(stderr, "usage: i2cseq BUS ADDR FILE\n"); return 2; }
  char dev[32]; snprintf(dev, sizeof dev, "/dev/i2c-%s", v[1]);
  int fd = open(dev, O_RDWR); if (fd < 0) { perror(dev); return 1; }
  if (ioctl(fd, I2C_SLAVE_FORCE, (long)strtol(v[2], 0, 0)) < 0) { perror("I2C_SLAVE"); return 1; }
  FILE *f = fopen(v[3], "rb"); if (!f) { perror(v[3]); return 1; }
  unsigned char p[2]; int n = 0, bad = 0;
  while (fread(p, 1, 2, f) == 2) { if (write(fd, p, 2) != 2) { if (!bad) fprintf(stderr, "write %d (reg 0x%02x) failed\n", n, p[0]); bad++; } n++; }
  printf("%s: %d writes, %d failed\n", v[3], n, bad); return bad ? 1 : 0;
}

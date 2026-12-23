#!/usr/bin/env python3
"""Writes a small Game Boy game to check the emulator with: python3 testgame.py test.gb

Stripes move across the screen, faster with the d-pad held. A tone plays whose pitch the buttons
change. The save memory counts how often the game was started."""
import sys

CODE = """
f3 31 fe ff             di; ld sp,$fffe
f0 44 fe 90 20 fa       wait for the end of the picture: ldh a,[LY]; cp 144; jr nz
af e0 40                turn the screen off to write its memory: xor a; ldh [LCDC],a
21 00 80 06 08          make tile 0 of stripes: ld hl,$8000; ld b,8
3e 0f 22 3e 33 22 05    ld a,$0f; ld [hl+],a; ld a,$33; ld [hl+],a; dec b
20 f7                   jr nz
21 00 98 01 00 04       fill the background with it: ld hl,$9800; ld bc,$0400
af 22 0b 78 b1 20 f9    xor a; ld [hl+],a; dec bc; ld a,b; or c; jr nz
3e e4 e0 47             the four grays: ld a,$e4; ldh [BGP],a
3e 80 e0 26             sound on: ld a,$80; ldh [NR52],a
3e 77 e0 24             loud: ld a,$77; ldh [NR50],a
3e ff e0 25             on both sides: ld a,$ff; ldh [NR51],a
3e 80 e0 11             a square tone: ld a,$80; ldh [NR11],a
3e f0 e0 12             that doesn't fade: ld a,$f0; ldh [NR12],a
3e 91 e0 40             screen on: ld a,$91; ldh [LCDC],a
3e 0a ea 00 00          open the save memory: ld a,$0a; ld [$0000],a
21 00 a0 34             count this start: ld hl,$a000; inc [hl]
f0 44 fe 90 20 fa       every frame, wait for the end of the picture
3e 20 e0 00             ask for the d-pad: ld a,$20; ldh [P1],a
f0 00 f0 00 2f e6 0f    ldh a,[P1] twice; cpl; and $0f
47                      ld b,a
3e 10 e0 00             ask for the buttons: ld a,$10; ldh [P1],a
f0 00 f0 00 2f e6 0f    ldh a,[P1] twice; cpl; and $0f
4f                      ld c,a
f0 43 3c 80 e0 43       move by one and by the d-pad: ldh a,[SCX]; inc a; add b; ldh [SCX],a
79 cb 37 e0 13          the pitch from the buttons: ld a,c; swap a; ldh [NR13],a
3e 86 e0 14             play it: ld a,$86; ldh [NR14],a
f0 44 fe 90 28 fa       wait for the next line: ldh a,[LY]; cp 144; jr z
18 ca                   jr to every frame
"""

code = bytes(int(value, 16) for line in CODE.strip().splitlines() for value in line[:24].split())
again = code.rindex(b"\xf0\x44\xfe\x90\x20\xfa")  # where every frame starts
code = code[:-1] + bytes([(again - len(code)) & 0xFF])

rom = bytearray(32768)
rom[0x100:0x104] = b"\x00\xc3\x50\x01"  # nop; jp $0150
rom[0x134:0x143] = b"PIXEL BRITE".ljust(15, b"\0")
rom[0x147:0x14A] = bytes([3, 0, 2])  # MBC1 with 8 KB of save memory and a battery
rom[0x14D] = -sum(value + 1 for value in rom[0x134:0x14D]) & 0xFF
rom[0x14E:0x150] = (sum(rom) + sum(code) & 0xFFFF).to_bytes(2, "big")
rom[0x150:0x150 + len(code)] = code
open(sys.argv[1], "wb").write(rom)

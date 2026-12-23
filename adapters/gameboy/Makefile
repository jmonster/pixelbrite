# make           builds the emulator for this computer into this folder, which is then an adapter
# make package   puts that adapter into the file that a server installs for this platform
# make test.gb   writes a small game to check it with
#
# The first build downloads SameBoy. SAMEBOY names a folder that already has it.

REVISION := 8a2e496b485f00794ae6bf9680287bd6a3d51935
SAMEBOY ?= sameboy
VERSION := $(shell sed -n 's/^ *"version": "\(.*\)",/\1/p' adapter.json)

ifeq ($(shell uname -s),Darwin)
PLATFORM := darwin-$(subst x86_64,amd64,$(shell uname -m))
CORE := gameboy_libretro.dylib
LINK := -dynamiclib -mmacosx-version-min=14.0
else
PLATFORM := linux-$(subst x86_64,amd64,$(shell uname -m))
CORE := gameboy_libretro.so
LINK := -shared -lm
endif

SOURCES := gameboy.c $(addprefix $(SAMEBOY)/Core/,gb.c apu.c camera.c display.c joypad.c mbc.c memory.c random.c \
           rumble.c save_state.c sgb.c sm83_cpu.c timing.c)
FLAGS := -std=gnu11 -O2 -fPIC -fvisibility=hidden -D_GNU_SOURCE -I$(SAMEBOY) -Wno-multichar -Wno-unused-result \
         -DGB_INTERNAL -DGB_VERSION='"1.0.4"' -DGB_DISABLE_TIMEKEEPING -DGB_DISABLE_REWIND \
         -DGB_DISABLE_DEBUGGER -DGB_DISABLE_CHEATS -DGB_DISABLE_CHEAT_SEARCH

$(CORE): gameboy.c boot.h Makefile | $(SAMEBOY)
	$(CC) $(FLAGS) -o $@ $(SOURCES) $(LINK)

$(SAMEBOY):
	mkdir -p $@.part
	curl -fsSL https://github.com/LIJI32/SameBoy/archive/$(REVISION).tar.gz | tar -xz -C $@.part --strip-components 1
	mv $@.part $@

package: $(CORE)
	cp $(SAMEBOY)/LICENSE LICENSE
	tar -czf gameboy-$(VERSION)-$(PLATFORM).tar.gz adapter.json LICENSE $(CORE)

test.gb: testgame.py
	python3 testgame.py $@

clean:
	rm -rf $(CORE) LICENSE test.gb gameboy-*.tar.gz sameboy

.PHONY: package clean

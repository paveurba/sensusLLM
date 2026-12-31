# The build is the kit's: kit/app.mk has the targets (make, make test, make run, make dist).
# make KIT=../sensus-kit   with a kit that is being changed, instead of the pinned one
KIT ?= kit

# HTTPS: host/net (from Slint Showcase) and BearSSL, which gets its random numbers and the time from host/net/net.c.
# The rules are of the same kind as app.mk's, with its compiler wrapper ($(CC) is kit/tools/ihu-cc.py: never clang directly).
BEARSSL    := third_party/bearssl
TLS_CFLAGS := -isystem host/net/libc -I$(BEARSSL)/inc -DBR_USE_WIN32_RAND=0 -DBR_USE_WIN32_TIME=0
OWN_OBJ    := build/net/net.o build/net/roots.o build/bearssl.lib
OWN_CFLAGS := -Ihost

include $(KIT)/app.mk

build/net/%.o: host/net/%.c host/net/net.h $(wildcard $(KIT)/host/*.h) Makefile $(KIT)/tools/ihu-cc.py | build
	@mkdir -p $(@D)
	$(CC) $(IHU_CFLAGS) -I$(KIT)/host $(TLS_CFLAGS) -c $< -o $@
build/bearssl.lib: $(patsubst $(BEARSSL)/src/%.c,build/bearssl/%.o,$(shell find $(BEARSSL)/src -name '*.c'))
	rm -f $@ && llvm-ar rcs $@ $^
build/bearssl/%.o: $(BEARSSL)/src/%.c Makefile $(KIT)/tools/ihu-cc.py
	@mkdir -p $(@D)
	@$(CC) $(IHU_CFLAGS) $(TLS_CFLAGS) -I$(BEARSSL)/src -w -c $< -o $@

# Builds the plugin that shows the state of OneDrive files in Dolphin. It needs
# only what Dolphin brings along on Arch: Qt 6, KIO, and a C++ compiler.
#
#   make            build it
#   make test       test it, without touching the real Dolphin or Syncline
#   sudo make install | uninstall

QMAKE   ?= qmake6
MOC     ?= $(shell $(QMAKE) -query QT_INSTALL_LIBEXECS)/moc
RCC     ?= $(shell $(QMAKE) -query QT_INSTALL_LIBEXECS)/rcc
HEADERS := $(shell $(QMAKE) -query QT_INSTALL_HEADERS)
PLUGINS := $(shell $(QMAKE) -query QT_INSTALL_PLUGINS)
KF      ?= /usr/include/KF6

BUILD := build
SO    := $(BUILD)/syncline-overlay.so
DEST  := $(DESTDIR)$(PLUGINS)/kf6/overlayicon

CXXFLAGS ?= -O2
CXXFLAGS += -std=c++20 -fPIC -Wall -Wextra -DQT_NO_CAST_FROM_ASCII -I. -I$(BUILD) \
	$(addprefix -isystem ,$(HEADERS) $(addprefix $(HEADERS)/,QtCore QtDBus QtTest) \
	$(addprefix $(KF)/,KIOCore KIO KCoreAddons))
LDLIBS := -lKF6KIOCore -lKF6CoreAddons -lQt6DBus -lQt6Core

$(SO): overlay.cpp overlay.h $(BUILD)/moc_overlay.cpp $(BUILD)/icons.cpp
	$(CXX) $(CXXFLAGS) $(LDFLAGS) -shared -o $@ overlay.cpp $(BUILD)/moc_overlay.cpp $(BUILD)/icons.cpp $(LDLIBS)

$(BUILD)/moc_overlay.cpp: overlay.h | $(BUILD)
	$(MOC) -I$(KF)/KIOCore -I$(HEADERS)/QtCore -I$(HEADERS) $< -o $@

$(BUILD)/icons.cpp: icons.qrc $(wildcard icons/*.svg) | $(BUILD)
	$(RCC) --name syncline icons.qrc -o $@

$(BUILD)/overlay_test: overlay_test.cpp overlay.h | $(BUILD)
	$(MOC) -I$(HEADERS)/QtCore -I$(HEADERS) $< -o $(BUILD)/overlay_test.moc
	$(CXX) $(CXXFLAGS) $(LDFLAGS) -o $@ overlay_test.cpp $(LDLIBS) -lQt6Test

$(BUILD):
	mkdir -p $@

# A bus and a home of its own.
test: $(SO) $(BUILD)/overlay_test
	HOME=$(CURDIR)/$(BUILD)/home PLUGIN=$(CURDIR)/$(SO) dbus-run-session -- $(BUILD)/overlay_test

install: $(SO)
	install -Dm755 $(SO) $(DEST)/syncline-overlay.so

uninstall:
	rm -f $(DEST)/syncline-overlay.so

clean:
	rm -rf $(BUILD)

.PHONY: test install uninstall clean

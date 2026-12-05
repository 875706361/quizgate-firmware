include $(TOPDIR)/rules.mk

PKG_NAME:=quizgate
PKG_VERSION:=1.5.0
PKG_RELEASE:=1
PKG_LICENSE:=MIT
PKG_MAINTAINER:=QuizGate

include $(INCLUDE_DIR)/package.mk

define Package/quizgate
  SECTION:=net
  CATEGORY:=Network
  TITLE:=Screen-time quiz gate for kids
  DEPENDS:=+nftables-json +kmod-nft-nat +kmod-nft-core +conntrack-tools
  URL:=https://github.com/875706361/quizgate
endef

define Package/quizgate/description
  按设备限制上网时长，时间到由 nftables 断网，手机自动弹出幼儿园/小学题目，
  全部答对后恢复上网并重新计时。家长在网页里挑选题目并推送。
endef

define Package/quizgate/conffiles
/etc/config/quizgate
endef

define Build/Prepare
endef

define Build/Compile
endef

define Package/quizgate/install
	$(INSTALL_DIR) $(1)/usr/bin
	$(INSTALL_BIN) ./files/quizgate-mipsel_24kc $(1)/usr/bin/quizgate
	$(INSTALL_DIR) $(1)/etc/init.d $(1)/etc/config $(1)/etc/quizgate
	$(INSTALL_DIR) $(1)/etc/rc.d $(1)/etc/uci-defaults
	$(INSTALL_BIN) ./files/quizgate.init $(1)/etc/init.d/quizgate
	$(INSTALL_CONF) ./files/quizgate.config $(1)/etc/config/quizgate
	$(INSTALL_DATA) ./files/config.json $(1)/etc/quizgate/config.json
	ln -sf ../init.d/quizgate $(1)/etc/rc.d/S95quizgate
	$(INSTALL_BIN) ./files/luci-theme-guard $(1)/etc/init.d/luci-theme-guard
	ln -sf ../init.d/luci-theme-guard $(1)/etc/rc.d/S19luci-theme-guard
	$(INSTALL_BIN) ./files/95-quizgate $(1)/etc/uci-defaults/95-quizgate
	$(INSTALL_BIN) ./files/97-quizgate-theme $(1)/etc/uci-defaults/97-quizgate-theme
	$(INSTALL_BIN) ./files/98-quizgate-wifi $(1)/etc/uci-defaults/98-quizgate-wifi
	$(INSTALL_BIN) ./files/99-quizgate-lan $(1)/etc/uci-defaults/99-quizgate-lan
endef

$(eval $(call BuildPackage,quizgate))

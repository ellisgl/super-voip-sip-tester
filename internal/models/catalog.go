package models

// The catalog. Values not listed in Verified are assumptions (PLAN.md §6.1): fix them when
// better information turns up, and move the field name into Verified with a source note.

var ciscoSIP = Provisioning{
	Protocols: []string{"tftp"},
	// OS79XX.TXT names the firmware image; RINGLIST.DAT and dialplan.xml are optional.
	Files:       []string{"?OS79XX.TXT", "SIPDefault.cnf", "SIP{MAC}.cnf", "?RINGLIST.DAT", "?dialplan.xml"},
	DHCPOptions: []int{150, 66},
}

var vtech = Provisioning{
	Protocols:   []string{"http", "https", "tftp", "ftp"},
	Files:       []string{"?{MODEL}.cfg", "{MODEL}_{MAC}.cfg"},
	DHCPOptions: []int{66},
	VendorClass: "VTech",
}

var vtechCheckSync = CheckSync{Events: []string{"check-sync"}}

var catalog = []*Model{
	{
		ID: "cisco-7940", Vendor: "Cisco", Name: "IP Phone 7940G (SIP)", FileModel: "7940", Format: FormatCisco,
		Firmware: "8.12", UserAgent: "Cisco-CP7940G/8.0", OUI: "000d28",
		Accounts: 2, LineKeys: 2,
		Provisioning: withVendorClass(ciscoSIP, "Cisco Systems, Inc. IP Phone CP-7940G"),
		RPID:         true,
		CheckSync:    CheckSync{Events: []string{"check-sync"}, Reboot: true},
		Verified:     []string{"LineKeys", "Provisioning.Files", "Provisioning.Protocols", "Provisioning.DHCPOptions"},
		Notes:        "SIP firmware only (no SCCP). TFTP only. MAC in file names is upper case.",
	},
	{
		ID: "cisco-7960", Vendor: "Cisco", Name: "IP Phone 7960G (SIP)", FileModel: "7960", Format: FormatCisco,
		Firmware: "8.12", UserAgent: "Cisco-CP7960G/8.0", OUI: "000d28",
		Accounts: 6, LineKeys: 6,
		Modules:      []Module{{ID: "7914", Name: "7914 Expansion Module", Keys: 14, Pages: 1}},
		MaxModules:   2,
		Provisioning: withVendorClass(ciscoSIP, "Cisco Systems, Inc. IP Phone CP-7960G"),
		RPID:         true,
		CheckSync:    CheckSync{Events: []string{"check-sync"}, Reboot: true},
		Verified:     []string{"LineKeys", "Provisioning.Files", "Provisioning.Protocols", "Provisioning.DHCPOptions"},
		Notes:        "SIP firmware only (no SCCP). Whether the 7914 works with SIP firmware is unconfirmed.",
	},
	{
		ID: "cisco-spa504g", Vendor: "Cisco", Name: "SPA504G", FileModel: "504G", Format: FormatSPA,
		Firmware: "7.6.2c", UserAgent: "Cisco/SPA504G-{fw}", OUI: "000e08",
		Accounts: 4, LineKeys: 4,
		Modules:    []Module{{ID: "spa500s", Name: "SPA500S", Keys: 32, Pages: 1}},
		MaxModules: 2,
		Provisioning: Provisioning{
			Protocols: []string{"tftp", "http", "https"},
			// The default Profile_Rule is /spa$PSN.cfg; Profile_Rule_B..D in it name the next files.
			Files:       []string{"spa{MODEL}.cfg"},
			DHCPOptions: []int{66, 150, 159, 160},
			VendorClass: "Cisco SPA504G",
		},
		RPID:       true,
		AutoAnswer: AutoAnswer{CallInfo: true},
		CheckSync:  CheckSync{Events: []string{"check-sync", "resync"}, Reboot: true},
		Verified:   []string{"LineKeys", "Modules", "Format", "Provisioning.Files"},
	},
	{
		ID: "aastra-6730i", Vendor: "Aastra", Name: "6730i", FileModel: "6730i", Format: FormatAastra,
		Firmware: "3.3.1.4305", UserAgent: "Aastra 6730i/{fw}", OUI: "00085d",
		Accounts: 6, LineKeys: 2, Keys: 8,
		Provisioning: Provisioning{
			Protocols:   []string{"tftp", "ftp", "http", "https"},
			Files:       []string{"aastra.cfg", "?{MODEL}.cfg", "{MAC}.cfg"},
			DHCPOptions: []int{66, 43},
			VendorClass: "AastraIPPhone6730i",
		},
		AutoAnswer: AutoAnswer{CallInfo: true, AlertInfo: []string{"info=alert-autoanswer", "intercom"}},
		CheckSync:  CheckSync{Events: []string{"check-sync"}},
		Verified:   []string{"LineKeys", "Keys", "Provisioning.Files", "Provisioning.Protocols"},
		Notes:      "No expansion module. Later files override earlier ones; settings changed on the phone win over all of them.",
	},
	{
		ID: "aastra-6731i", Vendor: "Aastra", Name: "6731i", FileModel: "6731i", Format: FormatAastra,
		Firmware: "3.3.1.4305", UserAgent: "Aastra 6731i/{fw}", OUI: "00085d",
		Accounts: 6, LineKeys: 2, Keys: 8,
		Provisioning: Provisioning{
			Protocols:   []string{"tftp", "ftp", "http", "https"},
			Files:       []string{"aastra.cfg", "?{MODEL}.cfg", "{MAC}.cfg"},
			DHCPOptions: []int{66, 43},
			VendorClass: "AastraIPPhone6731i",
		},
		AutoAnswer: AutoAnswer{CallInfo: true, AlertInfo: []string{"info=alert-autoanswer", "intercom"}},
		CheckSync:  CheckSync{Events: []string{"check-sync"}},
		Verified:   []string{"Keys", "Provisioning.Files", "Provisioning.Protocols"},
		Notes:      "No expansion module. Same files and format as the 6730i.",
	},
	{
		ID: "grandstream-gxp2120", Vendor: "Grandstream", Name: "GXP2120", FileModel: "gxp2120", Format: FormatGrandstream,
		Firmware: "1.0.8.56", UserAgent: "Grandstream GXP2120 {fw}", OUI: "000b82",
		Accounts: 6, LineKeys: 6, Keys: 7,
		Modules:    []Module{{ID: "gxp-ext", Name: "GXP Extension Module", Keys: 56, Pages: 1}},
		MaxModules: 2,
		Provisioning: Provisioning{
			Protocols: []string{"http", "https", "tftp"},
			// cfg<mac> without .xml is the legacy binary format (not supported: reported).
			Files:       []string{"cfg{mac}.xml|cfg{mac}|cfg.xml"},
			DHCPOptions: []int{66, 43},
			VendorClass: "Grandstream GXP2120",
		},
		AutoAnswer: AutoAnswer{CallInfo: true, AlertInfo: []string{"info=alert-autoanswer"}},
		CheckSync:  CheckSync{Events: []string{"check-sync", "resync"}, Reboot: true},
		Verified:   []string{"LineKeys", "Keys", "Modules", "MaxModules", "Format", "Provisioning.Files"},
		Notes:      "Multi-purpose key P-values (P323 mode, P301 account, P302 name, P303 value) are from firmware 1.0.8.x examples.",
	},
	{
		ID: "panasonic-kx-hdv230", Vendor: "Panasonic", Name: "KX-HDV230", FileModel: "KX-HDV230", Format: FormatPanasonic,
		Firmware: "01.133", UserAgent: "Panasonic_KX-HDV230/{fw} ({mac})", OUI: "0080f0",
		Accounts: 6, Keys: 24,
		Modules:    []Module{{ID: "kx-hdv20", Name: "KX-HDV20 DSS Console", Keys: 20, Pages: 2}},
		MaxModules: 5,
		Provisioning: Provisioning{
			Protocols:   []string{"http", "https", "tftp", "ftp"},
			Files:       []string{"?Config{MODEL}.cfg", "{mac}.cfg"},
			DHCPOptions: []int{66, 159, 160},
			VendorClass: "Panasonic SIP Phone",
		},
		AutoAnswer: AutoAnswer{CallInfo: true, AlertInfo: []string{"intercom", "info=alert-autoanswer"}},
		CheckSync:  CheckSync{Events: []string{"check-sync"}},
		Verified:   []string{"Keys", "Format", "Provisioning.Files"},
		Notes:      "Lines are on the 24 flexible keys. KX-HDV20 key count is from the KX-HDV130 guide (40 keys per console).",
	},
	{
		ID: "polycom-ip331", Vendor: "Polycom", Name: "SoundPoint IP 331", FileModel: "SPIP331", Format: FormatPolycom,
		Firmware: "4.0.15.1009", UserAgent: "PolycomSoundPointIP-SPIP_331-UA/{fw}", OUI: "0004f2",
		Accounts: 2, LineKeys: 2,
		Provisioning: Provisioning{
			Protocols: []string{"ftp", "tftp", "http", "https"},
			// The master file lists the rest in CONFIG_FILES; [PHONE_MAC_ADDRESS] expands there.
			Files:       []string{"{mac}.cfg|000000000000.cfg"},
			DHCPOptions: []int{160, 66},
			VendorClass: "Polycom-SPIP331",
			FTPUser:     "PlcmSpIp", FTPPassword: "PlcmSpIp",
		},
		AutoAnswer: AutoAnswer{AlertInfo: []string{"ring answer", "info=alert-autoanswer"}},
		CheckSync:  CheckSync{Events: []string{"check-sync"}, Reboot: true},
		Verified:   []string{"LineKeys", "Provisioning.Files", "Provisioning.DHCPOptions", "Provisioning.FTPUser"},
		Notes:      "No expansion module. BLF needs a resource list (attendant.uri) or attendant.resourceList entries.",
	},
	{
		ID: "vtech-vsp715", Vendor: "VTech", Name: "VSP715", FileModel: "VSP715", Format: FormatVTech,
		Firmware: "1.1.4.0", UserAgent: "VTech VSP715/{fw}", OUI: "0011a0",
		Accounts: 4, LineKeys: 4,
		Provisioning: vtech, CheckSync: vtechCheckSync, AutoAnswer: AutoAnswer{CallInfo: true},
		Verified: []string{"Provisioning.Files", "Format"},
	},
	{
		ID: "vtech-vsp725", Vendor: "VTech", Name: "VSP725", FileModel: "VSP725", Format: FormatVTech,
		Firmware: "2.0.6.0", UserAgent: "VTech VSP725/{fw}", OUI: "0011a0",
		Accounts: 3, LineKeys: 3, Keys: 12,
		Provisioning: vtech, CheckSync: vtechCheckSync, AutoAnswer: AutoAnswer{CallInfo: true},
		Verified: []string{"Accounts", "Keys", "Provisioning.Files", "Format"},
	},
	{
		ID: "vtech-vsp726", Vendor: "VTech", Name: "VSP726", FileModel: "VSP726", Format: FormatVTech,
		Firmware: "2.0.6.0", UserAgent: "VTech VSP726/{fw}", OUI: "0011a0",
		Accounts: 4, LineKeys: 4, Keys: 12,
		Provisioning: vtech, CheckSync: vtechCheckSync, AutoAnswer: AutoAnswer{CallInfo: true},
		Verified: []string{"Provisioning.Files", "Format"},
	},
	{
		ID: "vtech-vsp736", Vendor: "VTech", Name: "VSP736", FileModel: "VSP736", Format: FormatVTech,
		Firmware: "2.0.6.0", UserAgent: "VTech VSP736/{fw}", OUI: "0011a0",
		Accounts: 4, LineKeys: 4, Keys: 10,
		Provisioning: vtech, CheckSync: vtechCheckSync, AutoAnswer: AutoAnswer{CallInfo: true},
		Verified: []string{"Provisioning.Files", "Format"},
		Notes:    "DECT handset/headset pairing is not emulated.",
	},
	{
		ID: "yealink-t28p", Vendor: "Yealink", Name: "SIP-T28P", FileModel: "T28P", Format: FormatYealink,
		Firmware: "2.73.0.50", UserAgent: "Yealink SIP-T28P {fw}", OUI: "001565",
		Accounts: 6, LineKeys: 6, Keys: 10,
		Modules: []Module{
			{ID: "exp38", Name: "EXP38", Keys: 38, Pages: 1},
			{ID: "exp39", Name: "EXP39", Keys: 20, Pages: 2},
		},
		MaxModules: 6,
		Provisioning: Provisioning{
			Protocols:   []string{"http", "https", "tftp", "ftp"},
			Files:       []string{"y000000000000.cfg", "{mac}.cfg"},
			DHCPOptions: []int{66, 43},
			VendorClass: "yealink",
		},
		AutoAnswer: AutoAnswer{CallInfo: true, AlertInfo: []string{"info=alert-autoanswer", "answer-after=0"}},
		CheckSync:  CheckSync{Events: []string{"check-sync"}, RebootParam: true},
		Verified:   []string{"LineKeys", "Keys", "Modules", "Provisioning.Files", "Format"},
		Notes:      "Key type codes: 15 line, 16 BLF, 13 speed dial, 10 call park (memorykey/linekey/expansion_module.N.key).",
	},
}

func withVendorClass(p Provisioning, vc string) Provisioning {
	p.VendorClass = vc
	return p
}

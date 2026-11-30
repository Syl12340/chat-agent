package main

import (
	"os"
	"strings"
)

// A desktop Core uses a workstation-owned token and can opt into a separate
// provider. Production channel credentials, signing keys and provider routes
// must not cross from an inherited shell into the desktop process or its tools.
func isolateDevelopmentEnv() error {
	local := map[string]string{}
	for _, name := range []string{"ACCESS_TOKEN", "BASE_URL", "API_KEY", "MODEL", "CHAT_MODELS"} {
		if value, ok := os.LookupEnv("CHAT_DEV_" + name); ok {
			local["CHAT_"+name] = value
		}
	}
	for _, item := range os.Environ() {
		name, _, _ := strings.Cut(item, "=")
		if !deployEnvironmentKey(strings.ToUpper(name)) {
			continue
		}
		if err := os.Unsetenv(name); err != nil {
			return err
		}
	}
	for name, value := range local {
		if err := os.Setenv(name, value); err != nil {
			return err
		}
	}
	return nil
}

func deployEnvironmentKey(name string) bool {
	for _, prefix := range []string{"CHAT_", "QQ_OFFICIAL_", "ONEBOT_", "ASTRBOT_", "POCKET_", "ECNU_", "OPENAI_"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return name == "CREDENTIALS_DIRECTORY"
}

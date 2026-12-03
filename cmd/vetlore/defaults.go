package main

import "os"

// defaultConfig is the properties file used when --config is not given:
// $VETLORE_CONFIG, else vetlore.properties in the current folder, else
// workspace/vetlore.properties.
func defaultConfig() string {
	if p := os.Getenv("VETLORE_CONFIG"); p != "" {
		return p
	}
	if _, err := os.Stat("vetlore.properties"); err == nil {
		return "vetlore.properties"
	}
	return "workspace/vetlore.properties"
}

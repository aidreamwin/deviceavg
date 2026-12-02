package release

import "runtime"

// Repository is set by the release build to the repository publishing the installers.
var Repository = "aidreamwin/deviceavg"

func Executable(component string) string {
	return "deviceavg-" + component + executableSuffix()
}

func BinaryAsset(component string) string {
	return "deviceavg-" + component + "-" + runtime.GOOS + "-" + runtime.GOARCH + executableSuffix()
}

func executableSuffix() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

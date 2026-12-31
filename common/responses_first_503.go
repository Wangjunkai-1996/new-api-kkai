package common

const ResponsesFirst503Option = "ResponsesFirst503Mode"

func ValidResponsesFirst503Mode(mode string) bool {
	switch mode {
	case "off", "observe", "signed", "tools", "regeneration", "all",
		"signed+tools", "signed+regeneration", "tools+regeneration":
		return true
	}
	return false
}

package atomicfile

func lockFilePath(path string) string {
	return path + ".lock"
}

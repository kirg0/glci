package transfer

func ReadJUnitWithin(root string, names []string, limit int64) (JUnitReport, []string, error) {
	return readJUnit(root, names, limit)
}

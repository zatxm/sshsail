package term

func Resolve(index uint8, palette *[16][3]uint8) (uint8, uint8, uint8) {
	if index < 16 {
		value := palette[index]
		return value[0], value[1], value[2]
	}
	if index >= 232 {
		gray := 8 + (index-232)*10
		return gray, gray, gray
	}
	level := func(i uint8) uint8 {
		if i == 0 {
			return 0
		}
		return 55 + i*40
	}
	i := index - 16
	return level(i / 36), level((i % 36) / 6), level(i % 6)
}

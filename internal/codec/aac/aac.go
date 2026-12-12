// Package aac holds the tables an AAC AudioSpecificConfig or ADTS header is read with.
package aac

// SampleRates is the rate of each samplingFrequencyIndex below 13; 13 and 14 are reserved, 15 states the rate itself.
var SampleRates = [13]int{96000, 88200, 64000, 48000, 44100, 32000, 24000, 22050, 16000, 12000, 11025, 8000, 7350}

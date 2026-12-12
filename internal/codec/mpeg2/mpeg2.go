// Package mpeg2 holds the tables an MPEG-1 or MPEG-2 video sequence header is read with.
package mpeg2

// FrameRates is the frame rate of each frame_rate_code as a fraction; 0 and 9 to 15 are forbidden or reserved.
var FrameRates = [9][2]int{1: {24000, 1001}, 2: {24, 1}, 3: {25, 1}, 4: {30000, 1001}, 5: {30, 1}, 6: {50, 1}, 7: {60000, 1001}, 8: {60, 1}}

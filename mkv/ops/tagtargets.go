package ops

import "github.com/gravity-zero/mkvgo/mkv"

// tagUIDs are the UIDs a file's tags may target beside its tracks'.
type tagUIDs struct{ editions, chapters, attachments map[uint64]bool }

func tagUIDsOf(c *mkv.Container) tagUIDs {
	u := tagUIDs{map[uint64]bool{}, map[uint64]bool{}, map[uint64]bool{}}
	u.editions[c.ChaptersEdition.UID] = true
	u.addChapters(c.Chapters)
	for _, ed := range c.OtherEditions {
		u.editions[ed.UID] = true
		u.addChapters(ed.Chapters)
	}
	for _, a := range c.Attachments {
		u.attachments[a.ID] = true
	}
	return u
}

func (u tagUIDs) addChapters(chapters []mkv.Chapter) {
	for _, ch := range chapters {
		u.chapters[ch.ID] = true
		u.addChapters(ch.SubChapters)
	}
}

// keepTargets returns tags without the targets that were in the source and are not now: a tag's UID must match an
// element of its own file (RFC 9559 section 5.1.8.1.1). A tag left with no target goes too, or it would describe the
// whole file.
func keepTargets(tags []mkv.Tag, was, now tagUIDs) []mkv.Tag {
	var out []mkv.Tag
	for _, tag := range tags {
		gone := false
		keep := func(uids []uint64, was, now map[uint64]bool) []uint64 {
			var kept []uint64
			for _, uid := range uids {
				if was[uid] && !now[uid] {
					gone = true
					continue
				}
				kept = append(kept, uid)
			}
			return kept
		}
		tag.EditionUIDs = keep(tag.EditionUIDs, was.editions, now.editions)
		tag.ChapterUIDs = keep(tag.ChapterUIDs, was.chapters, now.chapters)
		tag.AttachmentUIDs = keep(tag.AttachmentUIDs, was.attachments, now.attachments)
		if gone && len(tag.TrackUIDs())+len(tag.EditionUIDs)+len(tag.ChapterUIDs)+len(tag.AttachmentUIDs) == 0 {
			continue
		}
		out = append(out, tag)
	}
	return out
}

// Package readout is what a person looking at records is shown, worked out
// once for every screen that shows it: the desktop app and the web interface.
//
// It reads records through browse and judge and concludes nothing of its own.
// An outcome is only ever a judge's verdict, or why there is none; a matrix
// grid is the record's own cells laid out by the axes it recorded; a
// comparison lines up what two or more records say; a live step is one the
// record says started and does not yet say ended.
package readout

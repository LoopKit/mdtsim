Two real Medtronic history pages, taken from MinimedKit's own tests
(MinimedKitTests/HistoryPageTests.swift: testHistoryPageCRC for the 551,
testDroppedBolus for the 523). Each is 1024 bytes of hex, the last two of
which are the page's CRC-16.

They are here as evidence rather than as input: they prove this
simulator's CRC and its reading of the bolus record against bytes a real
pump produced, not against the simulator's own idea of the format.

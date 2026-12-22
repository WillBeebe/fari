# Memoria on fari.fyi

The [Memoria repository](https://github.com/WillBeebe/memoria) owns this page, its Fari replay, and the prediction datasets. The checked-in files let the static site build without a compiler or network access.

Generated from [b0dbbd1](https://github.com/WillBeebe/memoria/commit/b0dbbd101eabc014552bd33ac1b6b57596b34d3f) (Sleeping Lake facelift, `CAT-MEM-001`..`004` `engineering.html`, and shared Catena 1.0 assets). See [the publishing guide](https://github.com/WillBeebe/memoria/blob/main/AGENTS.md) for updates. Record the source revision here when refreshing assets.

The asynchronous curiosity page and navigation link come from [d3c3e65](https://github.com/WillBeebe/memoria/commit/d3c3e65e0a1629abfc26803f497e2f62f54d7778). Run `make pulse-page` in Memoria with the Fari compiler and copy `build/site/pulse.html` here. The Go report reads only aggregate results.

The sleeping neighborhoods experiment and its navigation link come from [d99b85a](https://github.com/WillBeebe/memoria/commit/d99b85ac1a014b845bf5b0de238f4fc0c4027b45). In Memoria, run `make speculate` to replay the experiment and `make speculate-page` with the Fari compiler to render the report. Copy `build/site/speculate.html` here with the generated index. The report works offline without JavaScript.

The recursive neighborhoods comparison comes from [2790c01](https://github.com/WillBeebe/memoria/commit/2790c014ada0f3b57f8086c28c3cbd2faceaa280). In Memoria run `make neighborhood` to check the three studies and `make neighborhood-page` to render the four routing choices with the Fari compiler. Copy `build/site/neighborhood.html` and the regenerated index here.

The peer discovery study comes from [dd96db8](https://github.com/WillBeebe/memoria/commit/dd96db84655a56b60fb07844bbfc9f000d085b25). In Memoria run `make partners` to reproduce the saved histories and comparisons. Use `make partners-page` with the Fari compiler to render the interactive curves. Copy `build/site/partners.html` and the regenerated index here.

The [Consilium study](balance.html) comes from [Memoria 4c0af33](https://github.com/WillBeebe/memoria/commit/4c0af33ad80c3bc109fabf42e89754a42f529616). In that checkout run `make verify`, `make balance` and `make balance-page` with FARIC set. Copy the generated index and balance pages from `build/site/` together. The portable report includes Fari-compiled CSS and data from the reserved follow-up.

The [selective collaboration report](invite.html) comes from [Memoria 13aa8fc](https://github.com/WillBeebe/memoria/commit/13aa8fcf2d79d5be6838d0b28c8ea96f0ad09e5e). In Memoria run `make verify`, `make invite` and `make invite-page` with FARIC set. Copy the generated index and invite pages from `build/site/` together.

/* Fari's homepage: recorded conversations, a checker for them, and the compiler's real output.
   Programs run in this browser. Nothing is sent anywhere. */
(() => {
"use strict";

// Five recorded conversations. Every envelope below was signed by the real Fari
// stream with throwaway keys and checked by a second replica, so the page can
// verify it again. site_test.go replays all of them.
// The first one ran on a local Comlink call between two Nectere members.
const NECTERE_CAPTURE = [
    {"id":"c797f905189558e479e8abf51a281b3d5d8b9b3b64ebcdb27dad01b3992465bf","root":"e0fec206449123e1ed3598ed55963dc1423fe4fa881c1879b8bcbbae798866bf","envelope":{"from":"a","tokens":[64850,64869,64884,64882,64889,64800,64873,64878,64800,64818,64821,64816,64814],"kind":"say","salt":"1ff9b1dae1e70401802762b8e1728e13","seq":1,"sig":"juHqeypiyp+rJoHA9vDyDzbNwZPcs8WcYZcV0WSmO6SROgiMMk/3OPkD7n4LG7QhKROJ8R+iW6xCY7tK1zSCAQ=="}},
    {"id":"d1cec5aa9eb5572628f73b1835cd5fd67fd3900a3275e9a80b29fe4abd5856f0","root":"b2e09e3e6172d7a31b912db4a01f57a98e9a238f8bc7063dc5d5b6e7e99d8be6","envelope":{"from":"b","tokens":[64877,64883,64800,64879,64882,64800,64883,64869,64867,64879,64878,64868,64883,64831],"kind":"which","reply_to":"c797f905189558e479e8abf51a281b3d5d8b9b3b64ebcdb27dad01b3992465bf","salt":"74a8d837e288f0fa252f20fccadde82a","seq":2,"sig":"jAlu8EvWP0qJhLrLwFmUSD/Hn6WQa33nx9XHB2ZS7xfV34roMMq2n0a2q3lQp32A8u+qCcgQaHuQluESSA1BCA=="}},
    {"id":"626bf0df1d812363ec0c017a3c80bfb0432180409ca61e495f22f62c72be1634","root":"622738c0e243fb82e1df19bee19b9124c9f48c73dcac044d77f68a2eb6d9aa81","envelope":{"from":"a","tokens":[64818,64821,64816,64800,64877,64883,64814],"kind":"clarify","reply_to":"d1cec5aa9eb5572628f73b1835cd5fd67fd3900a3275e9a80b29fe4abd5856f0","salt":"1c14b00438778a23f016b1abaa315407","seq":3,"sig":"1d0to6jwSoPdT1gGaFB2OxuuMm1hflH1gg30LfjqjHXb5BQSHXTtoaSOKBaqT6oLYn0n5rBaVNRidPTjMnDcCw=="}}
  ];
const CALLS = {
  "nectere": {"protocol":"fari/stream/v1","call":"04242be8723f0a88e89df2a8597b34fbd254ff2a7fd8d24e3518cbe577f0656d","bundle":"74b30d1a64132271312d035d3c9cfe90dd346e5b1d971e4cbf352d3ad553256f","authors":[{"signing_key":"LXwYDN8o2l+rQUTf/F5heK/50/X5SWwXxa9aI8YnhJo=","encryption_key":"owxK/pyWt1RtJW6NuQOaPzTS5lwRtb0AKzwZBGsbLTo="},{"signing_key":"0a1QZptiXg/Id1OMC6+zTXpOCrx0117YRJPNMzEreno=","encryption_key":"Wl1j8s5/RJkhqc5qgBLY72eTTMKyrvYVxsxY22xp6X0="}]},
  "answer": {"protocol":"fari/stream/v1","call":"3d27d431d2c34dd574f49b5be1fd338242a034b9168315bbcda029ad3ad334f1","bundle":"7b42de32d6cb94e4384e01bbe9db5c69da83c2a92263521bbd34e105bd05b20a","authors":[{"signing_key":"2bYo8llINl+JfF0X2g8FEU2iPVj/XU2WKhwjKYlJ1lI=","encryption_key":"w1/Am5OkEPoNIapc5dkHJG81zrZBB8aQaXiZwHGLgmU="},{"signing_key":"KflOTtnWWUGih9f9oSCiTv5Tb5KATvO8U2dFdzD79FU=","encryption_key":"88FeDmk2frfarrPwN01LC4Fe/kAffpU9ZKkjkOt/pwI="}],"turns":[{"envelope":{"from":"a","tokens":[0,16,31,47,63],"kind":"say","salt":"d267ae9f88fd422bacac63ca7187da60","seq":1,"sig":"Wqq9Fwcx1SPR8xMiB4vcRRtrOatCNbm81UuMGycDVH2U5ObY+T9VvcIcPBR/QwC7wPOylO1tkbPnZLeMg3esDg=="},"id":"c7d05b95edd3d6fe1455b34c7edb0c5196ed3df66027fbd1fc9d35d0271bcd8e","root":"4950278de54eaace1b8db89a900466804c68cb7533c5853178be983657a25423"},{"envelope":{"from":"b","tokens":[0,16,31,47,63],"kind":"echo","reply_to":"c7d05b95edd3d6fe1455b34c7edb0c5196ed3df66027fbd1fc9d35d0271bcd8e","salt":"82923d3329ee023bdc04a024e1a0eac2","seq":2,"sig":"KE4+7VR70YPlr7FOx/us1dBi0WeK73UDAm1VVcQCTN/pt58RiFQ7NZQb8VcXd11RzYKqNMVI4GNVXwmR96HLAQ=="},"id":"479bf5b7af8516c44d3e6f767c91757e933bd3e5a3bb2d372fef0dc130ac04f6","root":"60ca1ca14079c47336e32d51614a0327836458e6a0f8621aefa86a60c9af5c79"}]},
  "done": {"protocol":"fari/stream/v1","call":"c7c8f2d1492744b605cf167bfbdbb9cfb223168aff40a605dcf2fff4037879bf","bundle":"67fd29db8a2f192eff153ca7416fc92f0b68f7334965757476d7de06d7d5b142","authors":[{"signing_key":"Q3im4frUX8hNN44EkdjqxiHSx9+WouJREDLqgcb31sI=","encryption_key":"q+gcd/Mc9w2zbtzZmBIv+kBK67cCmEhFIP0mu4eY7ws="},{"signing_key":"PUQtHLcYprMHw021rblnRCBJCd8SBwMSdFkU2dwGjuw=","encryption_key":"lh7kaLlSgnpFxSVQfpwv7uxH61wN2dL4yd5WV5Vpfmw="}],"turns":[{"envelope":{"from":"a","tokens":[7,0,6,1,7,3,7,3,6,5,6,4],"kind":"say","salt":"98ab29cfe61be5675b2e85115a002d06","seq":1,"sig":"bo7LlHbDEMjn9prVaqkuBTcXqD4bSk707nRdW1Ts2oGSHqjU1ZWV4F8Nmeq/wjxn2HD00fJcHWuzMBrx+JRjCw=="},"id":"11ad80f0699fc9812c8edbfb2c13cc8a1772c803671ff16bbc11aa4e03111bb5","root":"7fea7cb318e05bd2bc6ca023274b63c5255f0cd94662dd5fffddb90e990f1422"},{"envelope":{"from":"b","tokens":[7,0,6,1,7,3,7,3,6,5,6,4],"kind":"echo","reply_to":"11ad80f0699fc9812c8edbfb2c13cc8a1772c803671ff16bbc11aa4e03111bb5","salt":"4cfb458c5a4e3c43e21891748c1d7502","seq":2,"sig":"K69L6Mw068kJlUWJCgwmdVWDvjTn4oJ9regffELNmKF5P41W9816HShPXmPVv8RBPvQ3wjDwqufrYg60rEPIDQ=="},"id":"845c1acd46cc8c87baa356944310ab0a72175e1d65cca811c3bb9e74e6ccfba2","root":"360b010590ba9bb812e895a97fbf78072169d7f903e976cc8fbf98f9f7048388"}]},
  "repair": {"protocol":"fari/stream/v0","call":"8f40c3a6ef613057a63d9c7fd91ae7259a59b40eb9141134af7a875199b2e576","bundle":"22acd14670f9e2a30538156eaf71407f2c8facd7c488c2e1ff582b07668d9b2e","authors":[{"signing_key":"iY01pvPDogA6l7hciIy2xSAEQMKgup9d0zgpeNEQDJo=","encryption_key":"wJFL1qqs6+jhTTwRtcVttzUW0T63vo/3iEZ4+boikxk="},{"signing_key":"pkZGbkSR1G0EqYiJNDKDHXUsLvju7j3qteaV2YbI9fs=","encryption_key":"C8LuXBfDbA1q9/H47BDCacc942nf/8UjBz7kpkfAIxU="}],"turns":[{"envelope":{"from":"a","tokens":[1,3,5],"kind":"part","salt":"1601d7442ecdb362adab11c6ee6e722e","seq":1,"sig":"Ll8s1Q7Z9nTBJVvvnTzeH74dZvcqQ+oGrt/gK4eaL3Gsprw4m/loccfpuPOgWo20rgwcnieIGCyPmPyugTEEDQ=="},"id":"118806f9d8299bb83e90d46c3d1f80ef0ebc016b7bcffadd588bf7cdf4cc172e","root":"57d7e56319babd176c6ca8e7cc85a05c3a612eb54b3e24661bc9345c0d859979"},{"envelope":{"from":"a","tokens":[0,10,9,8,5],"kind":"end","reply_to":"118806f9d8299bb83e90d46c3d1f80ef0ebc016b7bcffadd588bf7cdf4cc172e","salt":"c6a6cba9bdf38413d18a7e8b761326a1","seq":2,"sig":"A9Iwu+YuASucqNnnBfa0LAaFg8hRTa+igOy0z4uhWAiwxP90hnQ+1kMvlEYf8A3CuTOE5JdQds90FJoKrNKBDQ=="},"id":"02f3661c7fa2398523ad0f8ee6c51b30674bcea48760bf1f396feaa99ef2dea4","root":"acf868f066ea610400156818b72a35c83034c648d476ec307236eebf17ecc973"},{"envelope":{"from":"b","tokens":[1,5,8,0,10,9,8,5],"kind":"echo","reply_to":"02f3661c7fa2398523ad0f8ee6c51b30674bcea48760bf1f396feaa99ef2dea4","salt":"cf09fe0606333f656b6f300dc7c37f88","seq":3,"sig":"JM0mO9whuA8W/IvYhv+DmAGTbC1G6IGL47cwChown3+0KA8FkK8DNQDF4RshUa8gvpI21DJVuVDCSdYcYr+HBg=="},"id":"3d2fc593532db369b0ef2eedaa5bb9792dc2ed520fe507a6c5d90d07dc06bdfe","root":"4bb98da3674c7d29e3025140c02a11bf1f3df09dd50990e2f172d849175eff08"},{"envelope":{"from":"a","tokens":[],"kind":"refer","reply_to":"3d2fc593532db369b0ef2eedaa5bb9792dc2ed520fe507a6c5d90d07dc06bdfe","salt":"d4c89b5feadcc1ac36ee84bccd9e9f23","seq":4,"sig":"YEsYmw0vdUQIuCqpJr9XnYNsjOpjB4wNYOuUqpY7WZKJXMjXBllPTZnkciBuWj9BupJm71kboYBlwum9tRxIDw=="},"id":"c0aaa7ea990fb98061ce39b3dff55bfaaab4ed1e3048a005c2ccb4f95a9cfd45","root":"b4e3b1e7f66a9f1c60987c744a81e6ad9fd575d218153b2da7e42407f8f4a85b"},{"envelope":{"from":"b","tokens":[],"kind":"which","reply_to":"c0aaa7ea990fb98061ce39b3dff55bfaaab4ed1e3048a005c2ccb4f95a9cfd45","salt":"762e79aaf1ff17395119f5337d3cc5ab","seq":5,"sig":"ee7R7B02miCnKrUA3UMJHCb3YM6TG2+FbFK7bl6Z9EvapjnULYMuNT6oO7kWv/OseJIMwAKGG47E7qbSUhK+CQ=="},"id":"c72b9f173b27d41848a5ce7097f416a9e171593fea248c3e664531382bbd7245","root":"718d072049dcb851e9490a6691c3b88dcafd9f994294839ca00ac8eb64f6cb2e"},{"envelope":{"from":"a","tokens":[1,3,5,0,10,9,8,5],"kind":"clarify","reply_to":"c72b9f173b27d41848a5ce7097f416a9e171593fea248c3e664531382bbd7245","salt":"688777bb5bc9944f1d467255dc0949c0","seq":6,"sig":"R83gfUCjjHejAkCB+23egS6tiKJY7wk8p3L24U/BDRMa6vyFA+zETnT8xtjS3aRxTwpVVkvTnwR0L67VVl3UCA=="},"id":"02710dfa510b47b656cd7e521673baa6997ebb7a724aa632ac77a57fe35ac103","root":"33f0115fa8f080d88b6578f70c0d8b0c5b131226ebe88df47325d0f47f07bbc9"},{"envelope":{"from":"b","tokens":[1,3,5,0,10,9,8,5],"kind":"echo","reply_to":"02710dfa510b47b656cd7e521673baa6997ebb7a724aa632ac77a57fe35ac103","salt":"3c4857d1c48fb7f24989b0c3626abd87","seq":7,"sig":"7mfZQOrtzmLnHTcoju6JceAW/pV/OPSH6GcOkejYt78qFMvv/M8+fa18rRJTC7U2unA1O5IOEwMXRf819SN9Cg=="},"id":"f174655462a18e6e1213ef3afbc395023470b30977a838770fe5bd48606f908e","root":"b20b8d78642469448c5a1b4ab294c470463179a2dea671529c29854125593935"}]},
  "stream": {"protocol":"fari/stream/v0","call":"9eb23385adfd572bcd04619c0de74b59d03c4eb1efa5a78e4f87a83fe75d3485","bundle":"64a2fcac09d6d55d4daf45b91753c54b80b55474f13f7591fe90eaaf91a5e8ca","authors":[{"signing_key":"Nc0OX7Dd9PnuTJF8chxqSu0vJt1fACm03sUtz2AaZ/M=","encryption_key":"cFcfSj981K40+RpPd/XJcmjzPEk2EDjBtdD6lEV+GWs="},{"signing_key":"GQq0UItJPEOJovwFjBgLR/vobVAleAChDI8VbQxTX9g=","encryption_key":"WETpI5jJgO37J4qw0vQQiTC5USwjwDaBvW/PP7gSUxo="}],"turns":[{"envelope":{"from":"a","tokens":[1,2],"kind":"part","salt":"ca06f54935dca47ed7697074ede5f429","seq":1,"sig":"AjseblIHFw3I9mY8USJdP92DwurY7Sz/Osflgxav+la7CTcPsp6QaHgRQvDpQniBgekCleKKb4JXA9bILURgBw=="},"id":"cbe8d0bf50d9cd008b4190855017889c05eab332d17c2351395ca4f8600231d6","root":"ded818e856c744c9d447bffcfc8628132c425f13489c2e8f960d02c481378af9"},{"envelope":{"from":"b","tokens":[9],"kind":"part","salt":"8e5e30f334394be565c9302e727246a9","seq":2,"sig":"MAzQUiHK2Q4rRAcpi9GUg/F6CUvg5yjsFMzImOaD/Aw31FZE3nOoYxsvRXLAhkjM/qnwyrxVQQGeBqWI8XAmCQ=="},"id":"5158162b1a31bf7f49129417b47ff815cc8d9c1ec595518de99d2fee6e08fc24","root":"c69484bcd4c7829a4ae986c8a94d6d38d035f43ea0f6957c67c27d30185fa6c3"},{"envelope":{"from":"a","tokens":[3],"kind":"part","reply_to":"cbe8d0bf50d9cd008b4190855017889c05eab332d17c2351395ca4f8600231d6","salt":"4d2a6899c2cef31487a62dd4d277d258","seq":3,"sig":"HagsxD1kEkV9Gi2WqaBnGbwBQbOxZJlypyfMmLqDdUPQPYLd3XId7GBTt1OAlb7up0H9hFzhrzSxe8cjVEGvAQ=="},"id":"3a584c816219b7efebe7107bf7824c3f71670e8ececfd95b5ea62770b12e2360","root":"8e41c6c0b07b1e869c251cf9c045bb6113a215a5e044da256496a8b9eaa5d059"},{"envelope":{"from":"b","tokens":[],"kind":"cancel","reply_to":"5158162b1a31bf7f49129417b47ff815cc8d9c1ec595518de99d2fee6e08fc24","salt":"089e70ed912bceccbbe32d756a242a33","seq":4,"sig":"nuOg/SQ/9lOIKSYu5Rp38Irs+Qbp4yuEvHkwLlqX27hJKABtIvbfwJtonqKGKhVYvljRGeQYfe4tzLE1houwDA=="},"id":"2f5110409ef507b57cd43b09357eb4b69a01c06943d56e791ced1aca90bd3554","root":"d32b23e38ebea5cf25bf889e7cba099a3aa581f2fc3b9d39a36387b388292513"},{"envelope":{"from":"a","tokens":[4],"kind":"end","reply_to":"3a584c816219b7efebe7107bf7824c3f71670e8ececfd95b5ea62770b12e2360","salt":"fd7e562b170b83be56b628052ae6ed9c","seq":5,"sig":"CjjlAwhbGMvXM+oN1/F/rDlG6Zoou6vtAW0PQmTYTNUDv1yOnbKTUeQxta1vaj0nR732x1U3EVqxtuJNaLjOBw=="},"id":"67f99b78a07e9f7a88f920d4cb9022dc0bc20abd352b7c12770bfa447b46d48a","root":"6e84c7744232819386bd73d50f8219b8e734f756c82f8d71c77e27bce5eed91b"}]},
  "vote0": {"protocol":"fari/stream/v1","call":"7cd432da6deea635de74ac3d32cfd275c7d5511bd16fd4b45e54050dbb81b50c","bundle":"9107bf028fe446ca708337e26bf521ae8d7f1ef5443636bf0420c9d1a5464247","authors":[{"signing_key":"FQYZUECbTbXg1xMYmxC5t+px2qGVYF2MRQtzaycm6U0=","encryption_key":"zJsABmLhqRyjAYJcXQPYOKluzwCQgylTgKR18MU8kC4="},{"signing_key":"d/3wg1b+CQLILZ7MKgOWq5HKlqBCvnCS2W7ZrST9QzQ=","encryption_key":"isjrFex0QxPGrCcFNlCqsZuzb+ghQA2PIqWEwbT5yDc="}],"turns":[{"envelope":{"from":"a","tokens":[7,3,6,8,6,9,7,0],"kind":"say","salt":"59ca89b611ad514dd4c36805b537b514","seq":1,"sig":"/QDcyFDn0sK/etpOdmCL+kmXhhp2zH88IDYV+Py9yERg3FNjPT99WmosLwLpY2A3PYtDZhm4FCDICkcTznfNAw=="},"id":"2154163c1830d7bff719b32528a073e7b5923ddea1bb13d0ea28f40bbf51cb6b","root":"1d6c85d4059a31bd553c9f8807e847b0aecc3551633b057ded30c7aec8b69436"},{"envelope":{"from":"b","tokens":[],"kind":"which","reply_to":"2154163c1830d7bff719b32528a073e7b5923ddea1bb13d0ea28f40bbf51cb6b","salt":"e560674a6d3ff55b640284001970e37c","seq":2,"sig":"hYc7pBfc5Q9OUBryAiVbIeUN9A35RWwlZRlg4On7oDXOAhU4pNPQSK4gxi+Yvor1PEvpkRrv6JO46dRBpnjnCA=="},"id":"543cb942e30cb3ff5aea46f9e7ba9ae5bca1325b26dc88c3f5472936493bb8c0","root":"30fcd51028a1d43ee7ce3315b50ced26c2e5b64bb16e0760153ee7101863c623"}]},
  "vote1": {"protocol":"fari/stream/v1","call":"d4dc7fb9a176ce8eada3ff99907e89a85dbab5d5534c6a6dadfe76ec60335b43","bundle":"a7a8591162dc2f66f571bbd82393915bfdf5651eb08cca03a3bad59128db6453","authors":[{"signing_key":"XoTE59gM3pQphPVa5mgYZGcXCWWi3wW6XwgFBiajvVY=","encryption_key":"XcRwlvhKKpM7Wi/FFHa1GVXXuM0chKziwwVYWQ2JN2U="},{"signing_key":"8iEm2I9EqDHU1fzBR1mpF78YL6JsbOqWGo3ZKFWOvV0=","encryption_key":"J9y3iGn0+fG3xfSWS8BT6PWPPos4sfWE9DtNQf/fXVc="}],"turns":[{"envelope":{"from":"a","tokens":[7,3,6,8,6,9,7,0],"kind":"say","salt":"f9cb92ff6a63b7ff822cd68023976ae2","seq":1,"sig":"2R7S7alnoGmoTgW54WlQqAJX/XazUhAxz9O421vlKx0+LVNWqo7nZSlDZpwteWxzzv/mw8G6nwTUPdhR+yo+Cw=="},"id":"57285d1d2fe55c8da8a30d78169d91eb313a25815d97ed13ed03a9e6c92184ff","root":"3cc245211d222ff5ccaac84d32f92a7b73c909d1bc281a5436acd6cf817fd893"},{"envelope":{"from":"b","tokens":[7,9,6,5,7,3],"kind":"echo","reply_to":"57285d1d2fe55c8da8a30d78169d91eb313a25815d97ed13ed03a9e6c92184ff","salt":"6ba04bb57d6a365e87c7b5e9230e6361","seq":2,"sig":"Q9ZSP+bkHDGXwfbWYjSzrCml8MRf2R92ZQfokykEU1rU/HbSbTngOMgns6x7IVhGXBwiq9zCf7pTBPWb6hcbCg=="},"id":"cb2dcf81687d69f1bcbb83a60aa982782ca87210f58efe985d8fd1d1f30ff472","root":"e98458750c418dc9be866367db5cd6aee570af32030ff571942e68866ef424ea"}]},
  "vote4": {"protocol":"fari/stream/v1","call":"f8163b380361f24613ae9ddb1e855a2fa95aa6efc5619f84e7708a35f9ad3a61","bundle":"5cf3c896e95e66ea8feba9df6534938d4f3c72ecb5ffb499fba7f7f6a3a16e58","authors":[{"signing_key":"BwbR1l8q9xusrbeqLZZ6xFXApG6jGiZkWdzh7ftvrZw=","encryption_key":"iYEDEgvNOq+dTGLdt2HseFT6G1sc40mmahIpbg1hMyM="},{"signing_key":"393VxJ62eFu4Z9jnsfnenlzmXEgVF9tF5olLa8KdNlo=","encryption_key":"D2a214W3DFjTdjfoK78oLpldflx3lBEE//UAFjoQkTo="}],"turns":[{"envelope":{"from":"a","tokens":[7,3,6,8,6,9,7,0],"kind":"say","salt":"ee155219f5587a6b0923345a91e84a37","seq":1,"sig":"d3WlFF902ByAgYzIO8vVg0XqIolz5DenjSsbuNHHk44hRtjCgHjd/oyuWYLTWj6gSD6k90339nz1QagxbyRwCQ=="},"id":"48cdfb5ab0d1dfd0039931d52f26bab0a5031b2ae611979d1bd0cc29dbf6869b","root":"cb10664c08dc101e8e4f44515afb598c2e466d08b1341d5fe67347c26212703a"},{"envelope":{"from":"b","tokens":[6,14,6,15],"kind":"refer","reply_to":"48cdfb5ab0d1dfd0039931d52f26bab0a5031b2ae611979d1bd0cc29dbf6869b","salt":"0a1208f09bcfaf8dd0b73e691f2be706","seq":2,"sig":"PhhL83eWwgKzL9OnxYeqNdgAne+904TvCrWC2OCBhrNJDA9JrozdoaFqh290S+e6lvdNM5PHXE3ehH43oYtXCg=="},"id":"4667dd7ea7563ebc0d427c116a73adf2f05cbd93baa5ff0501af8890cb44cba8","root":"8c1cc3082f525e53596fea89212ed7d26659b18ed8ef32c168f2fd0d27649bec"}]}
};
CALLS.nectere.turns = NECTERE_CAPTURE;

const SCENES = {
  nectere: {
    name: "The missing unit", names: { a: "Coordinator", b: "Worker" }, text: true,
    intro: "One agent tells another to retry in 250. The other one asks before it guesses.",
    steps: [
      { call: "nectere", i: 0, title: "Something is missing", text: "The worker gets a number and no unit. The message has its own name, F1, so anyone can point at it later." },
      { call: "nectere", i: 1, title: "It asks", text: "Guessing would have been quicker. It asks instead, and points at F1, so there’s no doubt what the question is about." },
      { call: "nectere", i: 2, title: "One answer", text: "The answer points at the question. A question can be answered once. Nothing here changes a task or gives anyone permission." }
    ]
  },
  answer: {
    name: "Five notes and an echo", names: { a: "A", b: "B" }, file: "answer.fari",
    intro: "A plays five notes. B plays them back, and the program checks every one.",
    steps: [
      { call: "answer", i: 0, title: "Five notes", text: "Each note can be any of 64. That makes 1,073,741,824 different tunes of five." },
      { call: "answer", i: 1, title: "The same five", text: "The program compares all five notes. If one were different, it would stop here." }
    ]
  },
  repair: {
    name: "Say it again", names: { a: "A", b: "B" }, file: "repair.fari",
    intro: "Two agents find out they heard different things, then sort it out.",
    steps: [
      { call: "repair", i: 0, title: "A starts early", text: "Three notes, marked as unfinished. Nobody can quote them yet." },
      { call: "repair", i: 1, title: "A finishes", text: "Five more notes close the message. Both sides now hold the same eight." },
      { call: "repair", i: 2, title: "B heard it differently", text: "Two notes are wrong. The signature is still good, because it proves who said this. It can’t prove they heard right." },
      { call: "repair", i: 3, title: "A points", text: "No new words. A only points at the message with the wrong notes." },
      { call: "repair", i: 4, title: "B asks which one", text: "The question stays open until A answers it." },
      { call: "repair", i: 5, title: "A answers once", text: "All eight notes again, pointing at the question. A second answer would be refused." },
      { call: "repair", i: 6, title: "Now they match", text: "The program compares the two tunes before it goes on." }
    ]
  },
  stream: {
    name: "Both at once", names: { a: "A", b: "B" }, source: "fari 1\n# docs/transport.md: two speakers, two open streams, one cancelled.\nfirst = a <part><01><02>\nother = b <part><09>\nmore = a <part><03> @first\ndrop = b <cancel> @other\nfinal = a <end><04> @more",
    intro: "Two agents talk at the same time. One changes its mind.",
    steps: [
      { call: "stream", i: 0, title: "A starts", text: "Two notes, marked as unfinished." },
      { call: "stream", i: 1, title: "So does B", text: "Each side can have one unfinished message open. They don’t get in each other’s way." },
      { call: "stream", i: 2, title: "A adds a note", text: "It has to point at its own last piece, so nothing can go missing in the middle." },
      { call: "stream", i: 3, title: "B takes it back", text: "Nobody can quote a cancelled message." },
      { call: "stream", i: 4, title: "A finishes", text: "The whole message is 1, 2, 3, 4." }
    ]
  },
  vote: {
    name: "Five reviewers vote", names: { a: "Coordinator", b: "Reviewer" }, file: "vote.fari", text: true,
    intro: "Should we ship? Three say yes, one says no, and one can’t say.",
    steps: [
      { call: "vote0", i: 0, tally: "", title: "The question goes out", text: "All five reviewers get the same word, each on a line of its own." },
      { call: "vote0", i: 1, who: "Reviewer 1", tally: "?", title: "One can’t say", text: "An empty which is how this program writes “I abstain.” It counts as a reply. It doesn’t count as a vote." },
      { call: "vote1", i: 1, who: "Reviewer 2", tally: "?yyy", title: "Three say yes", text: "Reviewers 3 and 4 send the same answer." },
      { call: "vote4", i: 1, who: "Reviewer 5", tally: "?yyyn", title: "One says no", text: "All five have replied, and four of them voted." },
      { call: "done", i: 0, tally: "?yyyn", title: "It passes", text: "The program wanted at least three votes and a majority. It got three out of four." },
      { call: "done", i: 1, who: "Reviewer 2", tally: "?yyyn", title: "Message received", text: "The reviewer reads it back and the program checks the word." }
    ]
  }
};
// How deep links used to number the steps still works: /1 is the first turn.
const RULES = {
  say: "one whole message, never empty.", part: "a piece of an unfinished message.",
  end: "closes the sender’s own open message.", cancel: "takes back the sender’s own open message.",
  which: "asks about something the other side said.", clarify: "answers an open question, once.",
  echo: "repeats something, pointing at it.", refer: "points at an earlier message.",
  teach: "an example to learn from, never an order."
};

function frameOf(sc, n) {
  const step = SCENES[sc].steps[n], turn = CALLS[step.call].turns[step.i];
  return { ...turn.envelope, id: turn.id, root: turn.root, step };
}
// Which step of the scene a reply points at. Each reviewer has their own copy of the first message.
function pointsAt(sc, n) {
  const f = frameOf(sc, n);
  if (!f.reply_to) return 0;
  const call = CALLS[f.step.call].turns, at = call.findIndex(t => t.id === f.reply_to);
  const hit = SCENES[sc].steps.findIndex(s => s.i === at && (s.call === f.step.call || at === 0 && /^vote/.test(f.step.call)));
  return hit + 1;
}
const escapeText = s => String(s).replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
// Nectere sends one token per byte, 0xFD00 plus the byte. Fari 1 and 2 spell a letter as two notes.
function wordsOf(sc, f) {
  if (!SCENES[sc].text || !f.tokens.length) return "";
  if (f.tokens[0] >= 0xfd00) return new TextDecoder().decode(Uint8Array.from(f.tokens, t => t & 255));
  let out = "";
  for (let i = 0; i < f.tokens.length; i += 2) out += String.fromCharCode(f.tokens[i] * 16 + f.tokens[i + 1]);
  return out;
}
const notesOf = f => f.tokens.length && f.tokens[0] >= 0xfd00 ? f.tokens.flatMap(t => [t >> 4 & 15, t & 15]) : f.tokens;
// The notes of one message, low to high. The title of the figure is the message itself, so this is decoration.
function tune(notes) {
  if (!notes.length) return "";
  const top = Math.max(...notes) > 15 ? 63 : 15, gap = notes.length > 16 ? 11 : 22, r = notes.length > 16 ? 3.6 : 6;
  const w = notes.length * gap + 12;
  return `<svg class="tune" viewBox="0 0 ${w} 58" width="${w}" height="58" aria-hidden="true">` + notes.map((v, i) => {
    const x = 9 + i * gap, y = 48 - v / top * 38;
    return `<path d="M${x} 56V${y.toFixed(1)}"/><circle cx="${x}" cy="${y.toFixed(1)}" r="${r}"/>`;
  }).join("") + "</svg>";
}
const glyphs = tokens => tokens.map(t => "&lt;" + String(t).padStart(2, "0") + "&gt;").join("");

function turnHTML(sc, n, on) {
  const scene = SCENES[sc], f = frameOf(sc, n), at = pointsAt(sc, n), words = wordsOf(sc, f);
  const what = words ? `<span class="words">“${escapeText(words)}”</span>`
    : f.tokens.length ? `<span class="notes">${glyphs(f.tokens)}</span>` : `<span class="hush">${f.kind === "which" ? "Which one?" : f.kind === "cancel" ? "Never mind." : "That one."}</span>`;
  return `<li class="turn ${f.from === "a" ? "me-a" : "me-b"}"><button type="button" class="bub k-${f.kind}" data-step="${n}" aria-pressed="${on}">` +
    `<span class="who">F${n + 1} · ${f.step.who || scene.names[f.from]} · <i>${f.kind}</i></span>${what}${tune(notesOf(f))}` +
    (at ? `<span class="ref">points at F${at}</span>` : "") + "</button></li>";
}
const chatHTML = (sc, n) => SCENES[sc].steps.map((_, i) => turnHTML(sc, i, i === n)).join("");
function tallyHTML(marks) {
  const word = { "?": "abstained", y: "yes", n: "no" };
  return `<p class="tally" aria-label="Votes so far">${[0, 1, 2, 3, 4].map(i =>
    `<span class="${marks[i] === "y" ? "yes" : marks[i] === "n" ? "nay" : marks[i] ? "abs" : ""}">${i + 1}<small>${word[marks[i]] || "waiting"}</small></span>`).join("")}</p>`;
}
function aboutHTML(sc, n) {
  const f = frameOf(sc, n), s = f.step;
  return `<p class="count">Message ${n + 1} of ${SCENES[sc].steps.length}</p><h3>${s.title}</h3><p>${s.text}</p>` +
    (s.tally !== undefined ? tallyHTML(s.tally) : "") + `<p class="rule"><b>${f.kind}</b> ${RULES[f.kind]}</p>`;
}

  const $ = (s, r = document) => r.querySelector(s);
  const $$ = (s, r = document) => Array.from(r.querySelectorAll(s));
  const press = (list, on) => list.forEach(b => b.setAttribute("aria-pressed", String(on(b))));

  /* ---- sound ----
     Pitches from wire/notation/sound.go. The saved recording uses 4 ms cells;
     here each note lasts long enough to hear. */
  const MILLI_HZ = [
    130813, 146832, 164814, 174614, 195998, 220000, 246942, 261626,
    293665, 329628, 349228, 391995, 440000, 493883, 523251, 587330,
    604540, 622254, 640487, 659255, 678573, 698456, 718923, 739989,
    761672, 783991, 806964, 830609, 854948, 880000, 905786, 932328,
    959647, 987767, 1016710, 1046502, 1077167, 1108731, 1141219, 1174659,
    1209079, 1244508, 1280975, 1318510, 1357146, 1396913, 1437846, 1479978,
    1523344, 1567982, 1613927, 1661219, 1709896, 1760000, 1811572, 1864655,
    1919294, 1975533, 2033421, 2093005, 2154334, 2217461, 2282438, 2349318
  ];
  const BEAT = 300;
  let audio = null, timers = [];
  const live = new Set();
  function wake() {
    const Ctx = window.AudioContext || window.webkitAudioContext;
    if (!Ctx) return false;
    audio ||= new Ctx();
    if (audio.state === "suspended") audio.resume();
    return true;
  }
  function tone(note, second, at, long = 0.44, loud = 0.15, side = second ? 0.35 : -0.35) {
    const osc = audio.createOscillator(), gain = audio.createGain();
    osc.type = second ? "sine" : "triangle";
    osc.frequency.value = MILLI_HZ[note] / 1000;
    // The lowest note is damped, so a pause between words stays a pause.
    const end = at + (note === 0 ? Math.min(long, 0.23) : long);
    gain.gain.setValueAtTime(0.0001, at);
    gain.gain.linearRampToValueAtTime(loud, at + 0.014);
    gain.gain.exponentialRampToValueAtTime(0.0001, end);
    osc.connect(gain);
    if (audio.createStereoPanner) {
      const pan = audio.createStereoPanner();
      pan.pan.value = side;
      gain.connect(pan).connect(audio.destination);
    } else gain.connect(audio.destination);
    live.add(osc);
    osc.onended = () => live.delete(osc);
    osc.start(at);
    osc.stop(end + 0.02);
  }
  // One token. A Nectere byte plays as two chords: its high half in the left ear, its low half in the right.
  function sing(token, second, at) {
    if (token < 64) return tone(token, second, at);
    [12, 8, 4, 0].forEach((shift, i) => tone(token >> shift & 15, second, at + (i > 1 ? BEAT / 2000 : 0), 0.145, i < 2 ? 0.05 : 0.11, i % 2 ? 1 : -1));
  }
  function hush() {
    timers.forEach(clearTimeout);
    timers = [];
    live.forEach(osc => osc.stop());
    live.clear();
    $$(".tune .on").forEach(el => el.classList.remove("on"));
    playOne.textContent = "Play this message";
    playAll.textContent = "Play it all";
  }

  /* ---- fari 5: an answer that can change ---- */
  const EVENTS = [
    {
      "answer": "Waiting.",
      "tone": "",
      "lines": [6, 10],
      "text": "A short piece of sound comes in, and it’s loud. Nobody has described it yet, so there’s nothing to compare.",
      "note": "Revision 1."
    },
    {
      "answer": "No, so far.",
      "tone": "",
      "lines": [7, 11, 12, 20],
      "text": "The caption says “quiet”. That doesn’t fit a loud sound. The answer is no, and it’s marked as early.",
      "note": "Revision 2."
    },
    {
      "answer": "Yes, so far.",
      "tone": "",
      "lines": [7, 11, 12, 19],
      "text": "The caption is corrected to “loud”. The early no is taken back.",
      "note": "Revision 3."
    },
    {
      "answer": "Yes, so far.",
      "tone": "",
      "lines": [13],
      "text": "No more sound is coming. The caption could still change, so the last answer stands while the program waits.",
      "note": "Still revision 3."
    },
    {
      "answer": "Yes. Final.",
      "tone": "good",
      "lines": [13, 19],
      "text": "Nothing can change any more. Only a final answer can be used as evidence, and somebody else still checks permission.",
      "note": "Revision 4."
    }
  ];
  const film = $("#film"), caption = $("#caption-code");
  let frame = 5;
  function showEvent(n) {
    frame = n;
    press($$("button", film), b => +b.dataset.r === n);
    const e = EVENTS[n - 1];
    $("#film-say").innerHTML = `<p class="big ${e.tone}">${e.answer}</p><p>${e.text}</p><p class="small mut">Receipt ${n}. ${e.note}</p>`;
    $$(".row", caption).forEach((row, i) => row.classList.toggle("lit", e.lines.includes(i + 1)));
  }
  $$("button", film).forEach(b => b.addEventListener("click", () => { stopFilm(); showEvent(+b.dataset.r); }));
  let filmTimer = 0;
  const filmPlay = $("#film-play");
  function stopFilm() {
    clearInterval(filmTimer);
    filmTimer = 0;
    filmPlay.textContent = "Play all five";
  }
  filmPlay.addEventListener("click", () => {
    if (filmTimer) return stopFilm();
    showEvent(1);
    filmPlay.textContent = "Stop";
    filmTimer = setInterval(() => { if (frame === 5) stopFilm(); else showEvent(frame + 1); }, 1700);
  });
  // The whole decision, exactly as caption.fari writes it.
  function decide(level, cue) {
    const loud = level >= 128;
    return cue === "loud" ? (loud ? "Yes" : "No") : cue === "quiet" ? (loud ? "No" : "Yes") : "Abstain";
  }
  let cue = "loud";
  const level = $("#level");
  function showDecision() {
    const v = +level.value, out = decide(v, cue);
    $("#level-out").textContent = v;
    level.setAttribute("aria-valuetext", v + (v >= 128 ? ", loud" : ", quiet"));
    $("#decide-out").textContent = out === "Abstain" ? "I can’t tell." : out + ".";
    $("#decide-why").textContent = out === "Abstain" ? "The caption is a word the rule doesn’t know, so it won’t guess."
      : `${v} is ${v >= 128 ? "at least" : "less than"} 128, so the sound was ${v >= 128 ? "loud" : "quiet"}. The caption ${out === "Yes" ? "agrees" : "says otherwise"}.`;
    press($$("#cues button"), b => b.dataset.cue === cue);
  }
  level.addEventListener("input", showDecision);
  $$("#cues button").forEach(b => b.addEventListener("click", () => { cue = b.dataset.cue; showDecision(); }));

  /* ---- the thinking loop's rule ---- */
  const ROWS = [
    {
      "tone": "bad",
      "say": "No.",
      "text": "Somebody is already doing that job. Its claim can’t be rewritten under them.",
      "reason": "never rewrite an active lease in place"
    },
    {
      "tone": "ask",
      "say": "Write it up. Someone else decides.",
      "text": "The coordinator may ask to close the goal. Closing it is a separate step.",
      "reason": "only authorized settlement path closes goal"
    },
    {
      "tone": "bad",
      "say": "No.",
      "text": "Only the coordinator, working inside its scope, may ask to close a goal.",
      "reason": "non-coordinator cannot propose settlement"
    },
    {
      "tone": "ask",
      "say": "Write it up. Someone else decides.",
      "text": "A proposal is only a request. Someone with the authority has to approve it.",
      "reason": "proposal awaits authorized approval"
    },
    {
      "tone": "good",
      "say": "Go ahead.",
      "text": "The coordinator was given this much room, so it doesn’t have to ask.",
      "reason": "within delegated budget and scope"
    },
    {
      "tone": "ask",
      "say": "Write it up. Someone else decides.",
      "text": "That’s more than the coordinator was given, so it has to ask.",
      "reason": "exceeds delegated budget or scope"
    },
    {
      "tone": "ask",
      "say": "Write it up. Someone else decides.",
      "text": "Helpers and small models can suggest things. They can’t approve their own ideas.",
      "reason": "recommendations never self-authorize"
    },
    {
      "tone": "bad",
      "say": "No.",
      "text": "That move isn’t on the list, so it can’t happen.",
      "reason": "unknown action kind"
    }
  ];
  const MOVES = new Set(["contract","retire_member","split_task","merge_tasks","reorder_tasks","start_verification","request_reproduction","route_discrepancy","assign_member","wake_member","expand","consolidate","yield","taper_model","escalate_model","invoke_helper","propose_settlement","emit_proposal"]);
  // First row that fits wins, as in action_authority in Nectere's policy.fari.
  function authority(move, boss, budget, scope, taken) {
    const known = MOVES.has(move);
    if (taken) return 0;
    if (move === "propose_settlement") return boss && scope ? 1 : 2;
    if (move === "emit_proposal") return 3;
    if (known && boss && budget && scope) return 4;
    if (known && boss) return 5;
    return known ? 6 : 7;
  }
  const move = $("#move");
  function showRule() {
    const row = authority(move.value, $("#who").value === "coordinator", $("#in-budget").checked, $("#in-scope").checked, $("#taken").checked);
    const r = ROWS[row];
    $("#rule-out").className = "big " + r.tone;
    $("#rule-out").textContent = r.say;
    $("#rule-why").innerHTML = `${r.text} <code>${r.reason}</code>`;
    $$("#rules li").forEach((li, i) => li.classList.toggle("lit", i === row));
  }
  [move, $("#who"), $("#in-budget"), $("#in-scope"), $("#taken")].forEach(el => el.addEventListener("change", showRule));

  /* ---- conversations ---- */
  const state = { sc: "nectere", n: 0, prog: "server", out: "go" };
  const chat = $("#chat"), playOne = $("#play-one"), playAll = $("#play-all");
  function renderChat() {
    const scene = SCENES[state.sc];
    press($$("#scenes button"), b => b.dataset.sc === state.sc);
    $("#scene-intro").textContent = scene.intro;
    chat.innerHTML = chatHTML(state.sc, state.n);
    $("#about").innerHTML = aboutHTML(state.sc, state.n);
    $("#look-inside").href = `#inspector/${state.sc}/${state.n + 1}`;
    $("#prev-turn").disabled = state.n === 0;
    $("#next-turn").disabled = state.n === scene.steps.length - 1;
    playOne.disabled = !frameOf(state.sc, state.n).tokens.length;
    scenePlayer.set(scene.file, scene.source);
    $("#scene-code").hidden = !scene.file && !scene.source;
    $("#nectere-note").hidden = state.sc !== "nectere";
  }
  function goTo(sc, n, write = true) {
    if (sc !== state.sc) scenePlayer.reset();
    state.sc = sc;
    state.n = n;
    renderChat();
    renderInspector();
    if (write) address(`#dialogue/${sc}/${n + 1}`);
  }
  // Keep the address in step without piling up history or moving the page.
  function address(hash) { if (location.hash !== hash) history.replaceState(null, "", hash); }

  chat.addEventListener("click", ev => {
    const b = ev.target.closest("button");
    if (!b) return;
    hush();
    goTo(state.sc, +b.dataset.step);
    $(`[data-step="${state.n}"]`, chat).focus({ preventScroll: true });
  });
  $$("#scenes button").forEach(b => b.addEventListener("click", () => { hush(); goTo(b.dataset.sc, 0); }));
  $("#prev-turn").addEventListener("click", () => { hush(); goTo(state.sc, Math.max(0, state.n - 1)); });
  $("#next-turn").addEventListener("click", () => { hush(); goTo(state.sc, Math.min(SCENES[state.sc].steps.length - 1, state.n + 1)); });

  // Plays one message from `from` milliseconds on and returns when it ends.
  function perform(sc, n, from, base) {
    const f = frameOf(sc, n), second = f.from === "b", wide = f.tokens.length && f.tokens[0] >= 64 && SCENES[sc].text;
    f.tokens.forEach((t, i) => {
      sing(t, second, base + (from + i * BEAT) / 1000);
      timers.push(setTimeout(() => {
        const dots = $$(`[data-step="${n}"] .tune circle`, chat);
        $$(".tune .on", chat).forEach(el => el.classList.remove("on"));
        (wide ? [dots[2 * i], dots[2 * i + 1]] : [dots[i]]).forEach(el => el && el.classList.add("on"));
      }, from + i * BEAT));
    });
    return from + Math.max(f.tokens.length * BEAT, 500) + 250;
  }
  playOne.addEventListener("click", () => {
    const busy = playOne.textContent === "Stop";
    hush();
    if (busy || !wake()) return;
    playOne.textContent = "Stop";
    timers.push(setTimeout(hush, perform(state.sc, state.n, 0, audio.currentTime + 0.04)));
  });
  playAll.addEventListener("click", () => {
    const busy = playAll.textContent === "Stop";
    hush();
    if (busy || !wake()) return;
    playAll.textContent = "Stop";
    let at = 0;
    const base = audio.currentTime + 0.05, sc = state.sc;
    SCENES[sc].steps.forEach((_, i) => {
      timers.push(setTimeout(() => goTo(sc, i, false), at));
      at = perform(sc, i, at, base);
    });
    timers.push(setTimeout(hush, at));
  });

  /* ---- running a program on the page: the same checker and interpreter as /player/ ---- */
  function runner(prefix) {
    const at = id => $(`#${prefix}-${id}`);
    const run = at("run"), stop = at("stop"), status = at("status"), pre = at("source"), edit = at("edit");
    let source = "", lines = [], rows = [], task = null, lit = null;
    function reset() {
      task?.stop();
      task = null;
      run.textContent = "Run it here";
      status.textContent = "";
      lit?.classList.remove("lit");
      stop.hidden = true;
    }
    function mark(line) {
      lit?.classList.remove("lit");
      lit = rows[line - 1];
      if (!lit) return;
      lit.classList.add("lit");
      const y = lit.offsetTop;
      if (y < pre.scrollTop || y + lit.offsetHeight > pre.scrollTop + pre.clientHeight) pre.scrollTop = y - pre.clientHeight * 0.35;
    }
    stop.addEventListener("click", () => { hush(); reset(); run.focus({ preventScroll: true }); });
    run.addEventListener("click", async () => {
      if (task) {
        task.setPaused(!task.paused);
        run.textContent = task.paused ? "Go on" : "Pause";
        return;
      }
      hush();
      const mine = task = new FariRun(), said = [], pace = () => 1;
      stop.hidden = false;
      status.textContent = "Checking the program…";
      run.textContent = "Pause";
      wake();
      try {
        for await (const event of mine.events(source, "")) {
          if (task !== mine) return;
          await mine.hold(0, pace);
          if (event.step) {
            mark(event.step);
            const result = event.iteration ? "pass " + event.iteration : event.test;
            status.textContent = `Line ${event.step}${result == null ? "" : ": " + result}`;
            await mine.hold(result == null ? 350 : 650, pace);
          } else if (event.Line && event.Tokens && event.Kind !== "part" && event.Kind !== "cancel") {
            for (const { note, line } of FariRun.notes(event, lines)) {
              status.textContent = "Line " + line;
              mark(line);
              if (audio?.state === "running") tone(note, event.From === "b", audio.currentTime);
              await mine.hold(event.Tokens.length > 12 ? 120 : BEAT, pace);
            }
          } else if (event.output) said.push(event.output);
        }
        status.textContent = said.length ? "It answered: " + said.join(" ") : "Finished. Every check passed.";
      } catch (error) {
        if (task !== mine) return;
        status.textContent = error.message;
      } finally {
        if (task === mine) {
          task = null;
          run.textContent = "Run it again";
          stop.hidden = true;
        }
      }
    });
    return {
      reset,
      set(file, text, still) {
        const next = text || (file && FariExamples[file]) || "";
        if (next === source) return;
        reset();
        source = next;
        lines = source.split("\n");
        rows = lines.map(FariSyntax.line);
        pre.replaceChildren(...rows.flatMap((row, i) => i ? ["\n", row] : [row]));
        pre.scrollTop = 0;
        run.hidden = !source || !!still;
        edit.hidden = !file;
        if (file) edit.href = "/player/?example=" + encodeURIComponent(file);
      }
    };
  }
  const scenePlayer = runner("scene"), progPlayer = runner("prog");

  /* ---- look inside one message ---- */
  const wire = $("#wire");
  let original = "";
  const CHECKS = [
    [/invalid envelope/, "This isn’t readable as a Fari message any more."],
    [/noncanonical/, "Same meaning, different spelling. Fari allows one spelling only, so nobody can slip in a second version."],
    [/sender or sequence/, "The place in line or the sender is wrong, so it can’t be the next message."],
    [/commitment or signature/, "The signature doesn’t fit these contents. Something changed after it was signed."],
    [/./, "The grammar refuses it before anyone looks at the signature."]
  ];
  // Rebuild the call up to this message, then open the text in the box as the next one.
  async function verify(text) {
    const step = SCENES[state.sc].steps[state.n], call = CALLS[step.call];
    const copy = await FariVerify.replica(call);
    for (let i = 0; i < step.i; i++) await copy.open(JSON.stringify(call.turns[i].envelope));
    return copy.open(text);
  }
  async function renderInspector() {
    const f = frameOf(state.sc, state.n), scene = SCENES[state.sc], at = pointsAt(state.sc, state.n), words = wordsOf(state.sc, f);
    const { step, id, root, ...envelope } = f;
    original = JSON.stringify(envelope);
    wire.value = original;
    $("#ins-pick").innerHTML = scene.steps.map((_, i) => `<button type="button" class="chip" data-n="${i}" aria-pressed="${i === state.n}">F${i + 1}<span class="vh"> of ${scene.name}</span></button>`).join("");
    $("#ins-name").textContent = `${scene.name}, message ${state.n + 1} of ${scene.steps.length}`;
    $("#ins-back").href = `#dialogue/${state.sc}/${state.n + 1}`;
    $("#ins-parts").innerHTML = [
      ["from", `Who said it. ${f.from === "a" ? scene.names.a : step.who || scene.names.b} is ${f.from}.`, f.from],
      ["tokens", words ? `The words “${escapeText(words)}”, spelled out.` : f.tokens.length ? "The notes." : "Empty. This message only points.", f.tokens.length + " in all"],
      ["kind", RULES[f.kind].replace(/^./, c => c.toUpperCase()), f.kind],
      ["reply_to", at ? `Points at F${at} by its fingerprint.` : "Not there, because it answers nothing.", f.reply_to || "none"],
      ["salt", "Sixteen random bytes, so two equal messages never look equal from outside.", f.salt],
      ["seq", "Its place in line. Nothing can be dropped or shuffled.", f.seq],
      ["sig", "The sender’s signature over everything above, and over everything said before it.", f.sig]
    ].map(([k, t, v]) => `<div><dt>${k}</dt><dd>${t}<code>${v}</code></dd></div>`).join("");
    $("#ins-id").textContent = id;
    $("#ins-root").textContent = root;
    say("Change something in the box, then check it.", "");
  }
  function say(text, tone, code) {
    const out = $("#ins-msg");
    out.className = "big " + tone;
    out.textContent = text;
    $("#ins-code").textContent = code || "";
  }
  async function check() {
    const text = wire.value;
    say("Checking…", "");
    try {
      const got = await verify(text);
      if (wire.value !== text) return;
      const f = frameOf(state.sc, state.n);
      if (got.id === f.id && got.root === f.root) say("It’s good. The signature fits, and so does its place in the conversation.", "good", "root " + got.root);
      else say("The signature fits a different message.", "bad");
    } catch (error) {
      if (wire.value !== text) return;
      if (error.message === "unsupported" || !window.crypto?.subtle) {
        say(text === original ? "Every byte matches the recording. This browser can’t check the signature itself." : "This is no longer the recorded message. This browser can’t check the signature itself.", text === original ? "good" : "bad");
      } else say(CHECKS.find(([re]) => re.test(error.message))[1], "bad", error.message);
    }
  }
  $("#ins-pick").addEventListener("click", ev => {
    const b = ev.target.closest("button");
    if (!b) return;
    hush();
    goTo(state.sc, +b.dataset.n, false);
    address(`#inspector/${state.sc}/${state.n + 1}`);
    $(`#ins-pick [data-n="${state.n}"]`).focus({ preventScroll: true });
  });
  $("#ins-check").addEventListener("click", check);
  $("#ins-reset").addEventListener("click", () => { wire.value = original; check(); });
  $("#ins-note").addEventListener("click", () => {
    const f = JSON.parse(original);
    if (f.tokens.length) f.tokens[0] = f.tokens[0] === 1 ? 2 : f.tokens[0] ^ 1; else f.tokens = [1];
    wire.value = JSON.stringify(f);
    check();
  });
  $("#ins-space").addEventListener("click", () => { wire.value = original.replace(",", ", "); check(); });

  /* ---- what faric makes ---- */
  const PROGRAMS = {
    "server": {
      "name": "server.fari",
      "file": "server.fari",
      "say": "Say hello, check that it was heard, then put it on a web page.",
      "outs": [
        {
          "id": "go",
          "label": "Go",
          "code": "// Code generated by faric from Fari source 1. DO NOT EDIT.\n// Source SHA256: f7f088ee93b9401be8d1e54693119a6d0313461310e8c6cc8f37906cba87d19b\n\npackage greeting\n\nimport \"errors\"\n\n// Hello evaluates a Fari program locally. A nil input uses the source default.\nfunc Hello(input []uint16) (string, error) {\n    if input != nil {\n        return \"\", errors.New(\"program does not declare input\")\n    }\n    return \"Hello, world!\", nil\n}",
          "cmd": "faric go -package greeting -func Hello -route / server.fari",
          "note": "The whole file. The compiler worked out the answer in advance, so the function only has to return it. It uses nothing outside Go’s standard library."
        },
        {
          "id": "rust",
          "label": "Rust",
          "code": "let v_hello = s.send(2, \"hello\", \"a\", \"say\", &[4, 8, 6, 5, 6, 12, 6, 12, 6, 15, 2, 12, 2, 0, 7, 7, 6, 15, 7, 2, 6, 12, 6, 4, 2, 1], \"\")?;\nlet v_heard = s.send(3, \"heard\", \"b\", \"echo\", &v_hello.tokens, &v_hello.id)?;\nif !(v_heard.tokens == v_hello.tokens) {\n    return s.fail(4, \"expect heard == hello\");\n}\ndrop(v_hello);\ns.serve(5, \"/\", &v_heard.tokens)?;\ndrop(v_heard);\nOk(())",
          "cmd": "faric rust server.fari",
          "note": "Part of a longer file. This version sends both messages, signs them and compares them while it runs."
        },
        {
          "id": "python",
          "label": "Python",
          "code": "v_hello = (4, 8, 6, 5, 6, 12, 6, 12, 6, 15, 2, 12, 2, 0, 7, 7, 6, 15, 7, 2, 6, 12, 6, 4, 2, 1)\n_last = v_hello\nv_heard = v_hello\n_last = v_heard\nif not ((v_heard == v_hello)):\n    raise FariRuntimeError(\"line 4: expect failed\")\nif \"/\" in _routes:\n    raise FariRuntimeError(\"line 5: duplicate route /\")\nif len(v_heard) == 0:\n    raise FariRuntimeError(\"line 5: serve requires nonempty payload at /\")\n_rt_1 = _f2_decode_text(v_heard)\n_routes[\"/\"] = _rt_1",
          "cmd": "faric python server.fari",
          "note": "Part of a longer file. The words travel as notes until the last step. The numbers are the notes for “Hello, world!”."
        },
        {
          "id": "run",
          "label": "What it does",
          "code": " 1  a  hello      <say><04><08><06><05><06><12><06><12><06><15><02><12><02><00><07><07><06><15><07><02><06><12><06><04><02><01>\n 2  b  heard      <echo><04><08><06><05><06><12><06><12><06><15><02><12><02><00><07><07><06><15><07><02><06><12><06><04><02><01>\n2 verified frames  root 40e677da1947a1e32b4e291af49b37bf1efa66364f8a5679328e1dfe7e16e10d\n{\"/\":\"Hello, world!\\n\"}",
          "cmd": "faric run server.fari -plan",
          "note": "Go and Rust each run the whole program. The page goes up only if every message matches. Each run makes new keys, so the long number at the end is different every time."
        },
        {
          "id": "differ",
          "label": "If they disagree",
          "code": "if x.StreamVersion != y.StreamVersion || x.Seq != y.Seq || x.Line != y.Line || x.Name != y.Name || x.From != y.From || x.Kind != y.Kind ||\n    x.parent != y.parent || !slices.Equal(x.Tokens, y.Tokens) {\n    return fmt.Errorf(\"Go and Rust disagree at frame %d (Go line %d, Rust line %d)\", i+1, x.Line, y.Line)\n}",
          "cmd": "faric run server.fari",
          "note": "Then nothing is published, and this is the message you get. The lines are from <a href=\"https://github.com/WillBeebe/fari/blob/v5.0.0/wire/internal/compare/compare.go\">compare.go</a>, which checks the two runs against each other."
        }
      ]
    },
    "snapshot": {
      "name": "snapshot.fari",
      "file": "snapshot.fari",
      "say": "Should the app save only the rows that changed, or everything? Three notes answer three yes-or-no questions.",
      "outs": [
        {
          "id": "go",
          "label": "Go",
          "code": "func Snapshot(input []uint16) (string, error) {\n    if input == nil {\n        input = fari_Snapshot_lit0\n    }\n    if len(input) == 0 || len(input) > 256 {\n        return \"\", errors.New(\"expected 1 to 256 input symbols\")\n    }\n    for _, symbol := range input {\n        if symbol > 15 {\n            return \"\", errors.New(\"input symbol outside 00-15\")\n        }\n    }\n    if slices.Equal(input, fari_Snapshot_lit0) {\n        return \"rows\", nil\n    } else {\n        return \"full\", nil\n    }\n}",
          "cmd": "faric go -package swarm -func Snapshot -route /snapshot snapshot.fari",
          "note": "It checks what it was given before it decides anything."
        },
        {
          "id": "python",
          "label": "Python",
          "code": "v_request = v_input\n_last = v_request\nv_eligible = (8, 10, 5)\n_last = v_eligible\nif (v_request == v_eligible):\n    v_choice = (7, 2, 6, 15, 7, 7, 7, 3)\n    _last = v_choice\n    if \"/snapshot\" in _routes:\n        raise FariRuntimeError(\"line 11: duplicate route /snapshot\")\n    if len(v_choice) == 0:\n        raise FariRuntimeError(\"line 11: serve requires nonempty payload at /snapshot\")\n    _rt_1 = _f2_decode_text(v_choice)\n    _routes[\"/snapshot\"] = _rt_1",
          "cmd": "faric python snapshot.fari",
          "note": "Part of a longer file. The eight notes spell “rows”."
        },
        {
          "id": "run",
          "label": "What it does",
          "code": " 1  a  request    <say><08><10><05>\n 2  b  eligible   <echo><08><10><05>\n 3  a  choice     <refer><07><02><06><15><07><07><07><03>\n3 verified frames  root 590f77bd3cdcbf63fb8ae69d6596d8f158b2f52042cd06e6b58169f98a340931\n{\"/snapshot\":\"rows\\n\"}",
          "cmd": "faric run snapshot.fari -plan",
          "note": "Go and Rust agreed on all three messages."
        }
      ]
    },
    "tier": {
      "name": "task_tier.fari",
      "file": "task_tier.fari",
      "say": "How big a model does this job need? The first line that fits decides.",
      "outs": [
        {
          "id": "go",
          "label": "Go",
          "code": "var l_chosen_5 string\nif fari_ClassifyTier_has_critical_words(in.Name) {\n    l_chosen_5 = \"critical\"\n} else if strings.Contains(in.Purpose, \"race condition\") || strings.Contains(in.Purpose, \"breaking change\") {\n    l_chosen_5 = \"critical\"\n} else if in.Paths >= uint64(10) {\n    l_chosen_5 = \"complex\"\n} else if fari_ClassifyTier_has_lite_words(in.Name) && in.Paths <= uint64(3) && (len(in_read_only_3) == 1 && in_read_only_3[0] == 1) {\n    l_chosen_5 = \"trivial\"\n} else {\n    l_chosen_5 = \"standard\"\n}",
          "cmd": "faric go -package routing -func ClassifyTier -route /tier task_tier.fari",
          "note": "The table became plain comparisons, in the same order."
        },
        {
          "id": "python",
          "label": "Python",
          "code": "if not _mm_5 and (_f2_set_match(\"in\", _f2_decode_text(_mc_1), _F2_SET_TUP_critical_words, _F2_SET_FS_critical_words)):\n    v_chosen = (6, 3, 7, 2, 6, 9, 7, 4, 6, 9, 6, 3, 6, 1, 6, 12)\n    _mm_5 = True",
          "cmd": "faric python task_tier.fari",
          "note": "One row of the table. The other four look the same."
        },
        {
          "id": "run",
          "label": "What it does",
          "code": " 1  a  answer     <say><07><03><07><04><06><01><06><14><06><04><06><01><07><02><06><04>\n1 verified frames  root fb97137a00bbd3036619d49ce36193fc42379ad50b5c0ff27aab52ce5594af46\n{\"/tier\":\"standard\\n\"}",
          "cmd": "faric run -target go task_tier.fari -plan",
          "note": "With nothing filled in, the job is “standard”. The two-way check only covers simpler programs, so this one runs once, in Go."
        }
      ]
    },
    "ladder": {
      "name": "ladder.fari",
      "file": "ladder.fari",
      "say": "Walk down a list of models until one is allowed and working. A person is the last resort.",
      "outs": [
        {
          "id": "go",
          "label": "Go",
          "code": "func fari_Pick_ref_pick_first_s(depth int, p_candidates string) (string, error) {\n    if depth > 16 {\n        return \"\", errors.New(\"refrain pick_first exceeded depth 16\")\n    }\n    l_head_6 := fari_Pick_firstOfStr(p_candidates)\n    _ = l_head_6\n    if len(l_head_6) == 0 {\n        return \"\", nil\n    }\n    if fari_Pick_has_allowed(l_head_6) && !fari_Pick_has_unavailable(l_head_6) {\n        return l_head_6, nil\n    }\n    rv_7, re_8 := fari_Pick_ref_pick_first_s(depth+1, fari_Pick_afterStr(p_candidates))\n    if re_8 != nil {\n        return \"\", re_8\n    }\n    return rv_7, nil\n}",
          "cmd": "faric go -package routing -func Pick ladder.fari",
          "note": "It may call itself 16 times and no more. That limit comes from the program."
        },
        {
          "id": "python",
          "label": "Python",
          "code": "def _f2_ref_pick_first(v_candidates: tuple[int, ...], _depth: int = 0) -> tuple[int, ...]:\n    if _depth > 16:\n        raise FariRuntimeError(\"refrain depth exceeded\")\n    _last: tuple[int, ...] = ()\n    _streams: dict[str, list[int]] = {}\n    v_head = _f2_encode_ascii_raw(_f2_first_of(_f2_decode_text(v_candidates)))\n    if (len(v_head) == 0):\n        return ()\n    if ((_f2_set_match(\"in\", _f2_decode_text(v_head), _F2_SET_TUP_allowed, _F2_SET_FS_allowed)) and ((not (_f2_set_match(\"in\", _f2_decode_text(v_head), _F2_SET_TUP_unavailable, _F2_SET_FS_unavailable))))):\n        return v_head\n    return _f2_ref_pick_first(_f2_encode_ascii_raw(_f2_after(_f2_decode_text(v_candidates))), _depth + 1)",
          "cmd": "faric python ladder.fari",
          "note": "The same walk, with the same limit."
        },
        {
          "id": "run",
          "label": "What it does",
          "code": "ruling: grant value=\"tier-b\" reason=\"first eligible candidate\"\nrecourse: [\"tier-b\" \"human-review\"]",
          "cmd": "faric run -target go ladder.fari -text",
          "note": "It skips the two broken models. The reason comes with the answer, and so does who to ask next."
        }
      ]
    },
    "migrate": {
      "name": "migrate.fari",
      "file": "migrate.fari",
      "say": "Move a busy agent to another machine without losing its messages.",
      "outs": [
        {
          "id": "go",
          "label": "Go",
          "code": "if err := s.Control(\"pause\", \"relay\", \"\", 0); err != nil {\n    return err\n}\nif err := s.Send(\"caller_a\", \"relay\", \"east\", \"say\", \"\", fari_lit0); err != nil {\n    return err\n}\nif err := s.Send(\"caller_b\", \"relay\", \"west\", \"say\", \"\", fari_lit1); err != nil {\n    return err\n}\nif err := s.Send(\"caller_a\", \"caller_b\", \"aside\", \"say\", \"\", fari_lit2); err != nil {\n    return err\n}\nif _, err := s.Await(\"aside\"); err != nil {\n    return err\n}\nif err := s.Control(\"migrate\", \"relay\", \"node_b\", 0); err != nil {\n    return err\n}\nif _, err := s.Await(\"west\"); err != nil {\n    return err\n}\nif _, err := s.Await(\"east\"); err != nil {\n    return err\n}",
          "cmd": "faric go migrate.fari",
          "note": "Pause, take two messages, move, then answer both from the new home."
        },
        {
          "id": "rust",
          "label": "Rust",
          "code": "s.control(\"pause\",\"relay\",\"\",0)?;\ns.send(\"caller_a\",\"relay\",\"east\",\"say\",\"\",&[6, 4, 6, 1, 7, 7, 6, 14])?;\ns.send(\"caller_b\",\"relay\",\"west\",\"say\",\"\",&[6, 4, 7, 5, 7, 3, 6, 11])?;\ns.send(\"caller_a\",\"caller_b\",\"aside\",\"say\",\"\",&[7, 3, 7, 4, 6, 9, 6, 12, 6, 12, 2, 0, 6, 8, 6, 5, 7, 2, 6, 5])?;\ns.wait(\"aside\")?;\ns.control(\"migrate\",\"relay\",\"node_b\",0)?;\ns.wait(\"west\")?;\ns.wait(\"east\")?;",
          "cmd": "faric rust migrate.fari",
          "note": "The same eight steps in Rust."
        },
        {
          "id": "run",
          "label": "What it does",
          "code": "still here\nstill here\ndusk\ndusk\ndawn\ndawn",
          "cmd": "faric run -target go local.fari -mailbox box -peer local=loopback -text",
          "note": "A rehearsal on one machine, with node_b swapped for a second copy next door. Both waiting messages are answered after the move."
        }
      ]
    },
    "caption": {
      "name": "caption.fari",
      "source": "fari 5\n\n# One signed 20 ms block and a revisable description of it.\nexport conversation caption_check\n    window pts audience reader events 2 bytes 1024 deadline 2000 ms\n    track speech PCM<16000,1,320> count 1 from comlink clock pcm read reader\n    track caption Utf8<0,16> count 1 from prompt clock pts read reader\n    map pcm to pts error 0 ms\n    join speech to caption unique\n    measure level = amplitude speech 0\n    measure cue = text caption 0\n    preview answer\n    final answer after all\nend\n\ndecision answer\n    let loud = level >= 128\n    return match cue\n        \"loud\"  -> if loud then Yes else No\n        \"quiet\" -> if loud then No else Yes\n        _       -> Abstain\n    end\nend",
      "still": true,
      "say": "Does the caption match the sound? This one is Fari 5, and it needs version 5 of the compiler.",
      "outs": [
        {
          "id": "go",
          "label": "Go",
          "code": "func Answer(level uint64, cue string) (Verdict, error) {\n    if uint64(len(cue)) > 16 {\n        return 0, fmt.Errorf(\"length %d outside [0,16]\", len(cue))\n    }\n    if !utf8.ValidString(cue) {\n        return 0, errors.New(\"invalid UTF-8 string\")\n    }\n    loud := (level >= 128)\n    _ = loud\n    f4v5 := cue\n    _ = f4v5\n    var f4v6 Verdict\n    f4v7 := false\n    if !f4v7 {\n        if f4v5 == \"loud\" {\n            var f4v8 Verdict\n            if loud {\n                f4v8 = VerdictYes\n            } else {\n                f4v8 = VerdictNo\n            }\n            f4v6 = f4v8\n            f4v7 = true\n        }\n    …",
          "cmd": "faric go -package caption caption.fari",
          "note": "The start of the decision. The rest of the 621 lines keep track of clocks, limits and corrections."
        },
        {
          "id": "erlang",
          "label": "Erlang",
          "code": "f_answer(_V1_level, _V2_cue) ->\n    begin\n    _V3_loud = (_V1_level >= 128),\n    case {_V2_cue} of\n        {<<\"loud\">>} -> case _V3_loud of true -> 'Yes'; false -> 'No' end;\n        {<<\"quiet\">>} -> case _V3_loud of true -> 'No'; false -> 'Yes' end;\n        {_} -> 'Abstain'\n    end\n    end.",
          "cmd": "faric erlang caption.fari",
          "note": "The same decision for Erlang. The file around it is an actor that a supervisor can restart."
        }
      ]
    }
  };
  function renderProgram() {
    const p = PROGRAMS[state.prog];
    if (!p.outs.some(o => o.id === state.out)) state.out = p.outs[0].id;
    const out = p.outs.find(o => o.id === state.out);
    press($$("#progs button"), b => b.dataset.prog === state.prog);
    $("#prog-say").textContent = p.say;
    $("#prog-name").textContent = p.name;
    progPlayer.set(p.file, p.source, p.still);
    $("#outs").innerHTML = p.outs.map(o => `<button type="button" class="chip" data-out="${o.id}" aria-pressed="${o.id === state.out}">${o.label}</button>`).join("");
    $("#out-code").textContent = out.code;
    $("#out-note").innerHTML = out.note;
    $("#out-cmd").textContent = out.cmd;
  }
  $$("#progs button").forEach(b => b.addEventListener("click", () => {
    hush();
    state.prog = b.dataset.prog;
    renderProgram();
    address(state.prog === "server" ? "#faric" : "#faric/" + state.prog);
  }));
  $("#outs").addEventListener("click", ev => {
    const b = ev.target.closest("button");
    if (!b) return;
    state.out = b.dataset.out;
    renderProgram();
    $(`#outs [data-out="${state.out}"]`).focus({ preventScroll: true });
  });

  /* ---- addresses other sites already link to ---- */
  function route() {
    const [page, name, n] = location.hash.slice(1).split("/");
    if ((page === "dialogue" || page === "inspector") && Object.hasOwn(SCENES, name)) {
      const k = Math.min(Math.max(parseInt(n, 10) || 1, 1), SCENES[name].steps.length) - 1;
      hush();
      goTo(name, k, false);
    } else if (page === "faric" && Object.hasOwn(PROGRAMS, name)) {
      state.prog = name;
      renderProgram();
    }
    const spot = page === "guide" && /^0?[1-4]$/.test(name || "") ? $("#guide-0" + (+name)) : name && document.getElementById(page);
    if (spot) spot.scrollIntoView();
  }
  window.addEventListener("hashchange", route);
  window.addEventListener("pagehide", () => { hush(); scenePlayer.reset(); progPlayer.reset(); });

  caption.replaceChildren(...caption.textContent.split("\n").map(FariSyntax.line).flatMap((row, i) => i ? ["\n", row] : [row]));
  showEvent(5);
  showDecision();
  showRule();
  renderChat();
  renderInspector();
  renderProgram();
  if (location.hash) route();
})();

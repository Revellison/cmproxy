# Optional icon regeneration script; run from the repository root with Pillow.
# Release builds embed the checked-in assets and do not require Python.
from pathlib import Path
from PIL import Image,ImageDraw
p=Path("internal/icons")
for name,dot in [('idle',None),('connecting','#ffd02f'),('connected','#15b96d'),('failed','#de263b')]:
 im=Image.new('RGBA',(1024,1024))
 d=ImageDraw.Draw(im)
 d.rounded_rectangle((0,0,1023,1023),230,'#ff760b')
 fg=Image.new('RGBA',im.size)
 f=ImageDraw.Draw(fg)
 for x in (94,478):
  f.rounded_rectangle((x,337,x+452,687),175,outline='white',width=88)
 f.rectangle((430,443,594,581),fill=None)
 f.rounded_rectangle((330,468,694,556),44,'white')
 im.alpha_composite(fg.rotate(45))
 if dot:d.ellipse((608,608,1020,1020),dot,'white',44)
 if not dot:
  im.save('packaging/icon.icns')
  im.save('packaging/icon.ico')
  im.resize((256,256),1).save('packaging/icon.png')
 im.resize((64,64),1).save(p/(name+'.png'))
 im.resize((64,64),1).save(p/(name+'.ico'))

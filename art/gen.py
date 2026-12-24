# One description -> SVG (web) + VectorDrawable (Android), so both apps show the same art.
import math, json, sys
INK="#000000"; LAV="#C4A1F5"; PALE="#E6D7FC"; WHITE="#FFFFFF"

def circle(cx,cy,r,fill=None,stroke=None,sw=0): return ("p", f"M{cx-r},{cy} a{r},{r} 0 1,0 {2*r},0 a{r},{r} 0 1,0 {-2*r},0 Z", fill, stroke, sw)
def rect(x,y,w,h,rx=0,fill=None,stroke=None,sw=0):
    if rx==0: d=f"M{x},{y} H{x+w} V{y+h} H{x} Z"
    else: d=(f"M{x+rx},{y} H{x+w-rx} A{rx},{rx} 0 0 1 {x+w},{y+rx} V{y+h-rx} A{rx},{rx} 0 0 1 {x+w-rx},{y+h} "
             f"H{x+rx} A{rx},{rx} 0 0 1 {x},{y+h-rx} V{y+rx} A{rx},{rx} 0 0 1 {x+rx},{y} Z")
    return ("p", d, fill, stroke, sw)
def path(d,fill=None,stroke=None,sw=0): return ("p", d, fill, stroke, sw)
def dashed(p0,p1,p2,p3,stroke=INK,sw=2.5,dash=6,gap=6):
    # sample a cubic bezier and cut it into dashes (VectorDrawable has no dash support)
    pts=[]
    for i in range(401):
        t=i/400; mt=1-t
        x=mt**3*p0[0]+3*mt*mt*t*p1[0]+3*mt*t*t*p2[0]+t**3*p3[0]
        y=mt**3*p0[1]+3*mt*mt*t*p1[1]+3*mt*t*t*p2[1]+t**3*p3[1]
        pts.append((x,y))
    segs=[]; acc=0; on=True; cur=[pts[0]]
    for a,b in zip(pts,pts[1:]):
        acc+=math.dist(a,b)
        if on: cur.append(b)
        if acc>=(dash if on else gap):
            if on and len(cur)>1: segs.append(cur)
            on=not on; acc=0; cur=[b]
    if on and len(cur)>1: segs.append(cur)
    d=" ".join("M"+" L".join(f"{x:.1f},{y:.1f}" for x,y in s) for s in segs)
    return ("p", d, None, stroke, sw)

S=3  # main line weight

link = (240,190,[
    circle(156,84,64,fill=PALE),
    circle(34,46,9,fill=LAV),
    # laptop
    rect(42,70,112,74,6,fill=WHITE,stroke=INK,sw=S),
    rect(50,78,96,58,3,fill=LAV),
    path("M62 96 H112 M62 106 H98 M62 116 H120",stroke=WHITE,sw=4),
    path("M30 148 H166 L160 158 H36 Z",fill=WHITE,stroke=INK,sw=S),
    # phone
    rect(182,96,34,62,7,fill=WHITE,stroke=INK,sw=S),
    rect(187,104,24,42,2,fill=LAV),
    path("M195 152 H203",stroke=INK,sw=2.5),
    # desk
    path("M14 162 H226",stroke=INK,sw=7),
    # path of the file from phone to laptop
    dashed((199,90),(196,40),(150,22),(122,52)),
    path("M131.5 50.5 L121.5 53.5 L122.7 42.3",stroke=INK,sw=2.5),
    # the file on its way
    rect(152,20,26,32,3,fill=WHITE,stroke=INK,sw=2.5),
    path("M158 30 H172 M158 37 H172 M158 44 H167",stroke=LAV,sw=3),
])

drop = (240,170,[
    circle(196,40,14,fill=LAV),
    # framed photo on the wall
    rect(96,18,84,62,4,fill=WHITE,stroke=INK,sw=S),
    path("M104 72 L126 46 L140 60 L152 50 L172 72 Z",fill=PALE,stroke=INK,sw=2.5),
    circle(118,34,6,fill=LAV,stroke=INK,sw=2),
    # open folder with papers
    rect(36,62,46,58,3,fill=WHITE,stroke=INK,sw=2.5),
    path("M44 74 H72 M44 82 H72 M44 90 H64",stroke=LAV,sw=3),
    path("M22 96 H48 L54 102 H92 V138 H22 Z",fill=LAV,stroke=INK,sw=S),
    path("M22 138 L30 108 H100 L92 138 Z",fill=PALE,stroke=INK,sw=S),
    # little stack of photos
    rect(126,104,34,30,3,fill=WHITE,stroke=INK,sw=2.5),
    rect(134,98,34,30,3,fill=WHITE,stroke=INK,sw=2.5),
    rect(139,103,24,15,1,fill=LAV),
    # plant
    path("M196 138 H218 L214 120 H200 Z",fill=WHITE,stroke=INK,sw=2.5),
    path("M207 120 C198 114 190 104 193 90 C204 94 209 106 207 120 Z",fill=LAV,stroke=INK,sw=2),
    path("M207 120 C209 106 216 96 229 95 C228 109 219 118 207 120 Z",fill=PALE,stroke=INK,sw=2),
    # shelf
    path("M12 141 H230",stroke=INK,sw=7),
])

def svg(name, art):
    w,h,shapes=art
    out=[f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {w} {h}" role="img" aria-hidden="true">']
    for _,d,fill,stroke,sw in shapes:
        a=f'd="{d}" fill="{fill or "none"}"'
        if stroke: a+=f' stroke="{stroke}" stroke-width="{sw}" stroke-linecap="round" stroke-linejoin="round"'
        out.append(f'<path {a}/>')
    out.append('</svg>')
    open(f"{name}.svg","w").write("".join(out))

def vd(name, art):
    w,h,shapes=art
    out=[f'<vector xmlns:android="http://schemas.android.com/apk/res/android" android:width="{w}dp" android:height="{h}dp" android:viewportWidth="{w}" android:viewportHeight="{h}">']
    for _,d,fill,stroke,sw in shapes:
        a=f'android:pathData="{d}"'
        if fill: a+=f' android:fillColor="{fill}"'
        if stroke: a+=f' android:strokeColor="{stroke}" android:strokeWidth="{sw}" android:strokeLineCap="round" android:strokeLineJoin="round"'
        out.append(f'<path {a}/>')
    out.append('</vector>')
    open(f"{name}.xml","w").write("\n".join(out))

for n,a in (("link",link),("drop",drop)):
    svg(n,a); vd("art_"+n,a)
print("ok")

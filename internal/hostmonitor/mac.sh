# Non-interactive macOS sampler. Only the fixed flags selected by the client
# reach this loop. Local sampling supplies fast counters from Mach instead.
export LC_ALL=C PATH=/usr/bin:/bin:/usr/sbin:/sbin
details() {
    case "$request" in *w*)
        printf 'kernel %s\nuser %s\n' "$(uname -r)" "$(id -un)"
        printf 'os %s\nmodel %s\n' "$(sw_vers -productVersion)" "$(sysctl -n hw.model)"
        printf 'arch %s\nchip %s\n' "$(uname -m)" "$(sysctl -n machdep.cpu.brand_string 2>/dev/null)"
        ;;
    esac
    case "$request" in *d*)
        df -lPk | awk '/^\/dev\// {print "disk", $0}'
        ;;
    esac
    case "$request" in *b*)
        diskutil list 2>/dev/null | awk '
            /^\/dev\/disk/ {container=$1}
            $1=="Physical" && $2=="Store" && $3 ~ /^disk[0-9]+s[0-9]+$/ {
                sub(/s[0-9]+$/, "", $3); print "parent",container,"/dev/"$3
            }'
        ;;
    esac
    case "$request" in *u*) who | awk 'NF {print "userlogin",$1}';; esac
    case "$request" in *p*)
        ps -axo pid=,pcpu=,rss=,ucomm= | awk 'NR<=8192 {print "proc",$0} NR==8193 {print "truncated";exit}'
        ;;
    esac
    case "$request" in *n*)
        netstat -an | awk '$1 ~ /^tcp/ && $6=="LISTEN" || $1 ~ /^udp/ && $5=="*.*" {print "listen",substr($1,1,3),$4} END{print "ports"}'
        ;;
    esac
    case "$request" in *i*)
        ifconfig -a | awk '/^[^[:space:]]+:/ {dev=$1;sub(/:$/,"",dev)} $1=="inet" || $1=="inet6" {print "addr",dev,$2}'
        ;;
    esac
}
if [ -n "$1" ]; then
    request=$1
    details
    printf '=end\n'
    exit
fi
[ "$(uname -s)" = Darwin ] || { echo '=unsupported'; exit; }
total=$(sysctl -n hw.memsize)
cores=$(sysctl -n hw.logicalcpu)
boot=$(sysctl -n kern.boottime | sed -n 's/.*sec = \([0-9]*\), usec.*/\1/p')
exec 3<&0
# top's initial reading covers time since boot. Use it for baselines only.
top -l SAMPLE_COUNT -s SAMPLE_INTERVAL -n 0 </dev/null | while IFS= read -r line; do
    case "$line" in 'CPU usage:'*) ;; *) continue;; esac
    IFS= read -r request <&3 || break
    printf 'cpu %s\ncores %s\ntotal %s\n' "$line" "$cores" "$total"
    printf 'elapsed %s %s\n' "$(date +%s)" "$boot"
    vm_stat | awk '
        /page size of/ {print "page",$8+0}
        /^Pages free:/ {print "free",$3+0}
        /^Pages inactive:/ {print "inactive",$3+0}
        /^Pages speculative:/ {print "speculative",$3+0}'
    case "$request" in *p*) ;; *)
        netstat -ibn | awk '$3 ~ /^<Link#/ && $1 != "lo0" {
            i=($4 ~ /^[0-9]+$/ ? 6 : 7); print "net",$1,$i,$(i+3)}'
        ;;
    esac
    case "$request" in *r*)
        printf 'load %s\n' "$(sysctl -n vm.loadavg | tr -d '{}')"
        ioreg -r -c IOBlockStorageDriver -d 1 -w 0 | awk '/"Statistics" = / {print "io",$0}'
        ;;
    esac
    details
    printf '=end\n'
done

package apikey

import (
	"slices"
	"strings"
	"time"
	"unicode/utf16"
)

const (
	MaxNameLength             = 100
	MaxDescriptionLength      = 255 // gateway api_key.description varchar(255)
	MaxCreditIntDigits        = 12
	MaxCreditFracDigits       = 10
	MaxCreditStoredFracDigits = 4
)

const creditLimitError = "积分上限须为大于 0 的十进制数（整数最多 12 位、小数最多 10 位且有效精度最多 4 位，末尾 0 可省略）"

// Draft 是创建/编辑对话框的纯表单快照。GroupsTouched 区分「目录加载成功」
// 与「用户确实修改授权」；编辑时未修改的授权必须保持 nil 三态。
type Draft struct {
	Name             string
	Description      string
	CreditLimit      string
	ExpireAt         time.Time
	HasExpiry        bool
	GroupIDs         []string
	GroupsReady      bool
	GroupsTouched    bool
	Original         Key
	OriginalGroupIDs []string
}

// FieldErrors 是表单字段的可展示错误；空串表示该字段合法。
type FieldErrors struct {
	Name        string
	Description string
	CreditLimit string
	ExpireAt    string
	Groups      string
}

// OK 报告全部字段是否通过校验。
func (e FieldErrors) OK() bool {
	return e.Name == "" && e.Description == "" && e.CreditLimit == "" && e.ExpireAt == "" && e.Groups == ""
}

// DraftFromKey 用密钥元数据初始化编辑草稿；不携带任何明文。
func DraftFromKey(key Key, loc *time.Location) Draft {
	if loc == nil {
		loc = time.UTC
	}
	key.ExpireAt = key.ExpireAt.In(loc)
	date := ""
	hasExpiry := !key.ExpireAt.IsZero()
	if hasExpiry {
		date = ExtractDatePart(key.ExpireAt.Format(time.RFC3339Nano), loc)
		_, hasExpiry = ParseLocalDate(date, loc)
	}
	d := Draft{
		Name:             key.Name,
		Description:      key.Description,
		HasExpiry:        hasExpiry,
		GroupIDs:         append([]string(nil), key.PlatformGroupIDs...),
		Original:         key,
		OriginalGroupIDs: append([]string(nil), key.PlatformGroupIDs...),
	}
	if key.CreditLimit != nil {
		d.CreditLimit = *key.CreditLimit
	}
	if hasExpiry {
		d.ExpireAt, _ = ParseLocalDate(date, loc)
	}
	return d
}

// ValidateDraft 按网关约束校验名称、描述、有界十进制额度、日期与创建授权。
// 编辑授权仅在用户显式修改后校验；目录未就绪时不会把未知授权判成空集。
func ValidateDraft(d Draft, creating bool, now time.Time) FieldErrors {
	var e FieldErrors
	if strings.TrimSpace(d.Name) == "" {
		e.Name = "名称不能为空"
	} else if utf16Length(d.Name) > MaxNameLength {
		e.Name = "名称最多 100 个字符"
	}
	if utf16Length(d.Description) > MaxDescriptionLength {
		e.Description = "描述最多 255 个字符"
	}
	e.CreditLimit = ValidateCreditLimit(d.CreditLimit)
	if d.HasExpiry {
		date, ok := ParseLocalDate(d.ExpireAt.Format("2006-01-02"), d.ExpireAt.Location())
		if !ok {
			e.ExpireAt = "请选择有效到期日"
		} else if creating {
			parsed, _ := time.Parse(time.RFC3339, ToRFC3339(date.Format("2006-01-02"), date.Location()))
			if !parsed.After(now) {
				e.ExpireAt = "到期日必须晚于当前时间"
			}
		}
	}
	if creating && (!d.GroupsReady || len(d.GroupIDs) == 0) {
		e.Groups = "请至少选择一个有效授权分组"
	}
	return e
}

// ValidateCreditLimit 校验网关 money.ParsePositive 的字符边界与落库
// decimal(18,4) 的有效精度，并只用十进制字符串判断是否大于 0；绝不经过
// float，避免极小值、超大值和精度丢失。小数末尾 0 不改变数值，可省略。
func ValidateCreditLimit(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	intPart, fracPart, hasDot := strings.Cut(value, ".")
	if intPart == "" || !allDigits(intPart) || len(intPart) > MaxCreditIntDigits {
		return creditLimitError
	}
	if hasDot {
		if fracPart == "" || !allDigits(fracPart) || len(fracPart) > MaxCreditFracDigits || strings.Contains(fracPart, ".") {
			return creditLimitError
		}
		if len(strings.TrimRight(fracPart, "0")) > MaxCreditStoredFracDigits {
			return creditLimitError
		}
	} else if strings.Contains(value, ".") {
		return creditLimitError
	}
	if strings.Trim(intPart+fracPart, "0") == "" {
		return "积分上限必须大于 0"
	}
	return ""
}

// CreateInputOf 把通过校验的创建草稿转为端口入参。无上限/无到期分别发 nil。
func CreateInputOf(d Draft) CreateInput {
	in := CreateInput{Name: strings.TrimSpace(d.Name), Description: strings.TrimSpace(d.Description), PlatformGroupIDs: sortedUnique(d.GroupIDs)}
	if value := strings.TrimSpace(d.CreditLimit); value != "" {
		in.CreditLimit = &value
	}
	if d.HasExpiry {
		value := ToRFC3339(d.ExpireAt.Format("2006-01-02"), d.ExpireAt.Location())
		in.ExpireAt = &value
	}
	return in
}

// UpdateInputOf 实现网关指针三态：未修改 nil，主动清空额度/到期发空串，
// 显式清空授权发指向非 nil 空数组的指针。授权目录未就绪或用户未修改时 nil。
func UpdateInputOf(d Draft) UpdateInput {
	in := UpdateInput{}
	if name := strings.TrimSpace(d.Name); name != strings.TrimSpace(d.Original.Name) {
		in.Name = &name
	}
	if description := strings.TrimSpace(d.Description); description != strings.TrimSpace(d.Original.Description) {
		in.Description = &description
	}
	if strings.TrimSpace(d.CreditLimit) != creditText(d.Original) {
		value := strings.TrimSpace(d.CreditLimit)
		in.CreditLimit = &value
	}
	oldDate, oldHasExpiry := keyDate(d.Original)
	newDate := ""
	if d.HasExpiry {
		newDate = d.ExpireAt.Format("2006-01-02")
	}
	if newDate != oldDate || d.HasExpiry != oldHasExpiry {
		value := ""
		if d.HasExpiry {
			value = ToRFC3339(newDate, d.ExpireAt.Location())
		}
		in.ExpireAt = &value
	}
	if d.GroupsReady && d.GroupsTouched && !slices.Equal(sortedUnique(d.GroupIDs), sortedUnique(d.OriginalGroupIDs)) {
		groups := sortedUnique(d.GroupIDs)
		if groups == nil {
			groups = []string{}
		}
		in.PlatformGroupIDs = &groups
	}
	return in
}

// NeedsClearGroupConfirmation 报告本次编辑是否会显式撤销全部现有授权。
func NeedsClearGroupConfirmation(d Draft) bool {
	return len(d.OriginalGroupIDs) > 0 && len(d.GroupIDs) == 0 && d.GroupsReady && d.GroupsTouched
}

// ParseLocalDate 严格解析本地自然日；拒绝 DateInput 不会产生的越界日期。
func ParseLocalDate(value string, loc *time.Location) (time.Time, bool) {
	if loc == nil {
		loc = time.UTC
	}
	t, err := time.ParseInLocation("2006-01-02", value, loc)
	return t, err == nil && t.Format("2006-01-02") == value
}

func creditText(key Key) string {
	if key.CreditLimit == nil {
		return ""
	}
	return strings.TrimSpace(*key.CreditLimit)
}

func keyDate(key Key) (string, bool) {
	if key.ExpireAt.IsZero() {
		return "", false
	}
	value := key.ExpireAt.Format("2006-01-02")
	return value, true
}

func sortedUnique(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	out := append([]string(nil), values...)
	slices.Sort(out)
	return slices.Compact(out)
}

// SelectActive 按 KeyID 选出唯一处于 active 展示状态的密钥；id 为空、未找到或重复命中均失败。
func SelectActive(keys []Key, id string, now time.Time) (Key, bool) {
	if id == "" {
		return Key{}, false
	}
	var found Key
	count := 0
	for _, key := range keys {
		if key.KeyID == id && ResolveStatus(key, now) == DisplayActive {
			found, count = key, count+1
		}
	}
	return found, count == 1
}

// ValidAuthorization 要求密钥授权分组非空且不含空串或重复 ID。
func ValidAuthorization(key Key) bool {
	seen := make(map[string]bool, len(key.PlatformGroupIDs))
	for _, id := range key.PlatformGroupIDs {
		if id == "" || seen[id] {
			return false
		}
		seen[id] = true
	}
	return len(seen) > 0 && len(seen) == len(key.PlatformGroupIDs)
}

func allDigits(value string) bool {
	for i := range len(value) {
		if value[i] < '0' || value[i] > '9' {
			return false
		}
	}
	return true
}

func utf16Length(value string) int {
	return len(utf16.Encode([]rune(value)))
}
